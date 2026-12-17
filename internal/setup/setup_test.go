package setup

// setup_test.go：Handler 层校验——CSRF 头、限频、安装锁定、状态脱敏。
// 不依赖真实数据库（test/install 的 DB 路径由友好错误分支覆盖到「连接失败」）。
import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newTestService(t *testing.T) *Service {
	t.Helper()
	return NewService("", "data/hub.env", nil, nil)
}

func postJSON(t *testing.T, h http.Handler, path, body string, csrf bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if csrf {
		req.Header.Set("X-Requested-With", "go-mon")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestStatusNoPassword 状态接口的预填不含任何密码字段。
func TestStatusNoPassword(t *testing.T) {
	s := NewService("postgres://admin:s3cret-pw@10.0.0.5:5433/prod?sslmode=require", "data/hub.env", nil, nil)
	req := httptest.NewRequest(http.MethodGet, "/api/setup/status", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status 应 200，实际 %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "s3cret-pw") {
		t.Fatalf("status 响应泄露密码: %s", body)
	}
	var st Status
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if !st.FromEnv || st.Prefill.Host != "10.0.0.5" || st.Prefill.Port != 5433 || st.Prefill.User != "admin" {
		t.Errorf("预填不符: %+v", st)
	}
	if st.Prefill.HasPassword != true {
		t.Errorf("HasPassword 应为 true（前端据此显示「留空沿用」）: %+v", st.Prefill)
	}
}

// TestGuardCSRF 写接口缺 CSRF 头返回 403。
func TestGuardCSRF(t *testing.T) {
	s := newTestService(t)
	rec := postJSON(t, s.Handler(), "/api/setup/test", `{}`, false)
	if rec.Code != http.StatusForbidden {
		t.Errorf("缺 CSRF 头应 403，实际 %d", rec.Code)
	}
	rec = postJSON(t, s.Handler(), "/api/setup/test", `{}`, true)
	if rec.Code == http.StatusForbidden {
		t.Error("带 CSRF 头不应 403")
	}
}

// TestRateLimit 超限返回 429。
func TestRateLimit(t *testing.T) {
	s := newTestService(t)
	h := s.Handler()
	for i := 0; i < 10; i++ {
		rec := postJSON(t, h, "/api/setup/test", `{}`, true)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("第 %d 次不应触发限频", i+1)
		}
	}
	rec := postJSON(t, h, "/api/setup/test", `{}`, true)
	if rec.Code != http.StatusTooManyRequests {
		t.Errorf("第 11 次应 429，实际 %d", rec.Code)
	}
}

// TestInstalledLock 安装完成后 setup API 与写接口全部锁定 404。
func TestInstalledLock(t *testing.T) {
	s := newTestService(t)
	s.mu.Lock()
	s.installed = true
	s.mu.Unlock()
	h := s.Handler()
	req := httptest.NewRequest(http.MethodGet, "/api/setup/status", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("installed 后 status 应 404，实际 %d", rec.Code)
	}
	rec = postJSON(t, h, "/api/setup/install", `{}`, true)
	if rec.Code != http.StatusNotFound {
		t.Errorf("installed 后 install 应 404，实际 %d", rec.Code)
	}
}

// TestRedirectOtherPaths 非 /setup 与资产路径 302 到 /setup。
func TestRedirectOtherPaths(t *testing.T) {
	s := newTestService(t)
	h := s.Handler()
	for _, p := range []string{"/", "/devices", "/alerts"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/setup" {
			t.Errorf("%s 应 302 到 /setup，实际 %d %s", p, rec.Code, rec.Header().Get("Location"))
		}
	}
	// webFS 为 nil 时 /setup 返回 404（不 panic）。
	req := httptest.NewRequest(http.MethodGet, "/setup", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("无 webFS 时 /setup 应 404，实际 %d", rec.Code)
	}
}

// TestRateLimiterWindow 窗口滑出后恢复允许。
func TestRateLimiterWindow(t *testing.T) {
	l := newRateLimiter(2, 20*time.Millisecond)
	if !l.allow("ip") || !l.allow("ip") {
		t.Fatal("前两次应允许")
	}
	if l.allow("ip") {
		t.Error("第三次应拒绝")
	}
	time.Sleep(40 * time.Millisecond)
	if !l.allow("ip") {
		t.Error("窗口滑出后应恢复允许")
	}
}

// TestTestConnectionUnreachable 测试连接走真实网络栈对不可达地址返回 connect 阶段错误。
// 使用 RFC 5737 保留地址（保证不可路由），5s 超时兜底。
func TestTestConnectionUnreachable(t *testing.T) {
	s := newTestService(t)
	res := s.Test(t.Context(), Form{Host: "192.0.2.55", Port: 5432, DB: "d", User: "u", SSLMode: "disable"})
	if res.OK || res.Stage != "connect" {
		t.Errorf("不可达地址应返回 stage=connect，实际: %+v", res)
	}
	if res.Error == "" {
		t.Error("应携带错误说明")
	}
}

// TestInstallRejectsShortPassword 密码长度校验不触库。
func TestInstallRejectsShortPassword(t *testing.T) {
	s := newTestService(t)
	if err := s.Install(t.Context(), Form{Host: "h", Port: 5432, DB: "d", User: "u"}, "short"); err == nil {
		t.Error("短密码应拒绝")
	}
}
