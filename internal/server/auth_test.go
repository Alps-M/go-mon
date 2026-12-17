package server

// auth_test.go：会话签发/校验纯件单测（E-1 会话代数 + L-4 有效期）。
// 不经 HTTP handler 直接测 sessionManager：
//   - HMAC 签名锁定 RFC 4231 已知向量；
//   - validate 的解析失败 / 签名篡改 / 过期分支均在触库前返回（nil store 安全）；
//   - epoch 查询失败 / settings 加载失败按"拒绝"处理（死池即时报错，fail-closed）；
//   - 完整"签发→校验→epoch 自增失效→过期→删除用户失效"链路依赖真实库，
//     沿用 storage 包集成测试约定：GOMON_DATABASE_URL 未设置时跳过。
//
// deadStore 指向 127.0.0.1:1（必然立即拒连，绝无悬挂等待），任何查询即时报错。
import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"go-mon/internal/storage"
)

// deadStore 构造指向必然拒连地址的 Store：用于覆盖 validate/issue 的
// "查库失败"分支与 newSessionManager 的 settings 加载失败分支。
func deadStore(t *testing.T) *storage.Store {
	t.Helper()
	pool, err := pgxpool.New(context.Background(),
		"postgres://go-mon:go-mon@127.0.0.1:1/go-mon?connect_timeout=2")
	if err != nil {
		t.Fatalf("pgxpool.New: %v", err)
	}
	t.Cleanup(pool.Close)
	return storage.New(pool, nil)
}

// testKey 构造 32 字节测试密钥（不入库、不打印）。
func testKey(b byte) []byte {
	key := make([]byte, 32)
	for i := range key {
		key[i] = b + byte(i)
	}
	return key
}

// TestSessionSignRFC4231 锁定签名算法：RFC 4231 Test Case 2 的
// HMAC-SHA256 固定向量（key=Jefe，data="what do ya want for nothing?"）。
func TestSessionSignRFC4231(t *testing.T) {
	// sign 不触库，store 为 nil 安全。
	m := &sessionManager{key: []byte("Jefe")}
	const want = "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843"
	if got := m.sign("what do ya want for nothing?"); got != want {
		t.Fatalf("sign = %s, want RFC 4231 向量 %s", got, want)
	}
	// 确定性：同一输入重复签名结果一致。
	if m.sign("x") != m.sign("x") {
		t.Fatal("sign 应确定性")
	}
	// 密钥不同签名不同。
	m2 := &sessionManager{key: []byte("JefeX")}
	if m2.sign("what do ya want for nothing?") == want {
		t.Fatal("不同密钥应产生不同签名")
	}
}

// TestSessionValidateRejectsBeforeDB validate 的触库前拒绝分支：
// 解析失败 / MAC 篡改 / 载荷篡改 / 已过期——均不查库（nil store 安全）。
func TestSessionValidateRejectsBeforeDB(t *testing.T) {
	m := &sessionManager{key: testKey(1)} // 以下用例均在触库前返回
	now := time.Unix(1700000000, 0)
	// 合法形态的过期 token：exp = now-1（签名有效但已过期）。
	expiredPayload := fmt.Sprintf("42:%d:3", now.Unix()-1)
	expired := expiredPayload + ":" + m.sign(expiredPayload)
	// 合法形态的未过期 token（供篡改用）。
	validPayload := fmt.Sprintf("42:%d:3", now.Add(time.Hour).Unix())
	valid := validPayload + ":" + m.sign(validPayload)
	// MAC 篡改：翻转最后一个 hex 字符。
	flip := func(c byte) string {
		if c == '0' {
			return "1"
		}
		return "0"
	}
	tamperedMAC := valid[:len(valid)-1] + flip(valid[len(valid)-1])
	// 载荷篡改：uid 改成 43，MAC 保持原值。
	tamperedPayload := "43:" + validPayload[len("42:"):] + ":" + m.sign(validPayload)

	cases := []struct {
		name  string
		token string
	}{
		{"空串", ""},
		{"段数不足", "42:123"},
		{"非数字字段", "abc:123:3:ff"},
		{"MAC 段多余冒号拼接", "1:2:3:4:5:6"}, // %s 贪婪吞掉余段 → 签名不匹配
		{"MAC 篡改", tamperedMAC},
		{"载荷篡改（改 uid 不改 MAC）", tamperedPayload},
		{"已过期（签名有效）", expired},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if uid, ok := m.validate(context.Background(), c.token, now); ok || uid != 0 {
				t.Fatalf("应拒绝：uid=%d ok=%v", uid, ok)
			}
		})
	}
}

// TestSessionValidateDBFailureFailsClosed 签名与有效期均合法、
// 但 epoch 查询失败 → 按无效处理（宁可要求重新登录，不放行无法核实的会话）。
func TestSessionValidateDBFailureFailsClosed(t *testing.T) {
	m := &sessionManager{store: deadStore(t), key: testKey(1)}
	now := time.Unix(1700000000, 0)
	payload := fmt.Sprintf("42:%d:7", now.Add(time.Hour).Unix())
	token := payload + ":" + m.sign(payload)
	if uid, ok := m.validate(context.Background(), token, now); ok || uid != 0 {
		t.Fatalf("查库失败应拒绝（fail-closed）: uid=%d ok=%v", uid, ok)
	}
}

// TestSessionIssueDBFailure epoch 加载失败时 issue 返回错误而非签发弱 token。
func TestSessionIssueDBFailure(t *testing.T) {
	m := &sessionManager{store: deadStore(t), key: testKey(1)}
	if _, err := m.issue(context.Background(), 1, time.Now()); err == nil {
		t.Fatal("epoch 加载失败时 issue 应返回错误")
	}
}

// TestNewSessionManagerDBFailure settings 加载失败（非 ErrNotFound）返回错误。
func TestNewSessionManagerDBFailure(t *testing.T) {
	if _, err := newSessionManager(deadStore(t)); err == nil {
		t.Fatal("settings 查询失败应返回错误")
	}
}

// TestSessionIssueValidateRoundTrip 完整会话生命周期（需真实库）：
// 签发格式与段语义 → 校验通过 → epoch 自增旧 token 即时失效 → 过期拒绝 →
// 换密钥拒绝 → 用户删除（epoch 查询 ErrNotFound）兜底失效。
func TestSessionIssueValidateRoundTrip(t *testing.T) {
	dsn := os.Getenv("GOMON_DATABASE_URL")
	if dsn == "" {
		t.Skip("GOMON_DATABASE_URL not set; skip 集成测试（对齐 storage 包约定）")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)

	// 专用测试用户（用户名唯一，幂等播种，结束清理）。
	const uname = "__session_rt_test__"
	var uid int64
	if err := pool.QueryRow(ctx, `
		INSERT INTO users (username, password_hash) VALUES ($1, 'not-a-hash')
		ON CONFLICT (username) DO UPDATE SET password_hash = EXCLUDED.password_hash
		RETURNING id`, uname).Scan(&uid); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, uid) })

	m := &sessionManager{store: storage.New(pool, nil), key: testKey(9)}
	now := time.Unix(1700000000, 0)

	// ① 签发：四段 uid:expiry:epoch:mac，段语义正确。
	token, err := m.issue(ctx, uid, now)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	parts := strings.Split(token, ":")
	if len(parts) != 4 {
		t.Fatalf("token 段数 = %d, want 4: %q", len(parts), token)
	}
	if parts[0] != strconv.FormatInt(uid, 10) {
		t.Fatalf("uid 段 = %q, want %d", parts[0], uid)
	}
	exp, _ := strconv.ParseInt(parts[1], 10, 64)
	if exp != now.Add(sessionTTL).Unix() {
		t.Fatalf("expiry 段 = %d, want now+sessionTTL(%v)", exp, sessionTTL)
	}
	epoch, _ := strconv.ParseInt(parts[2], 10, 64)

	// ② 校验通过；有效期内最后一刻仍有效。
	if got, ok := m.validate(ctx, token, now); !ok || got != uid {
		t.Fatalf("合法 token 校验失败: uid=%d ok=%v", got, ok)
	}
	if _, ok := m.validate(ctx, token, time.Unix(exp-1, 0)); !ok {
		t.Fatal("过期前一刻仍应有效")
	}

	// ③ epoch 自增（改密/禁用/角色变更的管理动作）→ 旧 token 立即失效；
	//    重新签发携带新代数并恢复有效。
	if _, err := pool.Exec(ctx, `UPDATE users SET session_epoch = session_epoch + 1 WHERE id=$1`, uid); err != nil {
		t.Fatalf("bump epoch: %v", err)
	}
	if _, ok := m.validate(ctx, token, now); ok {
		t.Fatal("epoch 自增后旧 token 应立即失效")
	}
	token2, err := m.issue(ctx, uid, now)
	if err != nil {
		t.Fatalf("reissue: %v", err)
	}
	newEpoch, _ := strconv.ParseInt(strings.Split(token2, ":")[2], 10, 64)
	if newEpoch != epoch+1 {
		t.Fatalf("重签 token epoch = %d, want %d+1", newEpoch, epoch)
	}
	if _, ok := m.validate(ctx, token2, now); !ok {
		t.Fatal("重签 token 应有效")
	}

	// ④ 过期拒绝：以 sessionTTL+1min 之前的时刻签发，此刻已过期。
	tokenOld, err := m.issue(ctx, uid, now.Add(-sessionTTL-time.Minute))
	if err != nil {
		t.Fatalf("issue expired: %v", err)
	}
	if _, ok := m.validate(ctx, tokenOld, now); ok {
		t.Fatal("过期 token 应拒绝")
	}

	// ⑤ 密钥不同 → 签名不通过。
	m2 := &sessionManager{store: m.store, key: testKey(10)}
	if _, ok := m2.validate(ctx, token2, now); ok {
		t.Fatal("不同密钥签发的 token 应拒绝")
	}

	// ⑥ 用户删除 → epoch 查询 ErrNotFound → 兜底失效。
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, uid); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	if _, ok := m.validate(ctx, token2, now); ok {
		t.Fatal("用户删除后 token 应失效")
	}
}
