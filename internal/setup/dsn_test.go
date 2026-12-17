package setup

// dsn_test.go：DSN 组装/解析/脱敏与 env 文件写入的纯逻辑校验。
// 密码泄露面是本包的核心安全属性——脱敏断言（JSON 序列化无密码）为一等公民用例。
import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestBuildDSNSpecialChars 密码含 @ / : 等特殊字符时经 URL 转义可无损往返。
func TestBuildDSNSpecialChars(t *testing.T) {
	f := Form{Host: "db.local", Port: 5433, DB: "go-mon", User: "go-mon",
		Password: "p@ss/w:ord", SSLMode: "disable"}
	dsn, err := BuildDSN(f)
	if err != nil {
		t.Fatalf("BuildDSN 不应报错: %v", err)
	}
	if !strings.Contains(dsn, "sslmode=disable") {
		t.Errorf("DSN 应携带 sslmode: %q", dsn)
	}
	p, err := ParseForm(dsn)
	if err != nil {
		t.Fatalf("ParseForm 往返不应报错: %v", err)
	}
	if p.Host != "db.local" || p.Port != 5433 || p.DB != "go-mon" || p.User != "go-mon" || !p.HasPassword {
		t.Errorf("往返拆解不符: %+v", p)
	}
}

// TestBuildDSNValidation 缺失字段 / 非法端口 / 非法 sslmode 均拒绝。
func TestBuildDSNValidation(t *testing.T) {
	base := Form{Host: "h", Port: 5432, DB: "d", User: "u", SSLMode: "disable"}
	bad := []struct{ name string; mutate func(*Form) }{
		{"缺 host", func(f *Form) { f.Host = " " }},
		{"端口 0", func(f *Form) { f.Port = 0 }},
		{"端口越界", func(f *Form) { f.Port = 70000 }},
		{"缺库名", func(f *Form) { f.DB = "" }},
		{"缺用户", func(f *Form) { f.User = "" }},
		{"非法 sslmode", func(f *Form) { f.SSLMode = "bogus" }},
	}
	for _, tc := range bad {
		f := base
		tc.mutate(&f)
		if _, err := BuildDSN(f); err == nil {
			t.Errorf("%s: 应报错", tc.name)
		}
	}
	// 空密码合法（沿用 env 密码路径）；sslmode 空回退 disable。
	f := base
	f.Password = ""
	dsn, err := BuildDSN(f)
	if err != nil {
		t.Fatalf("空密码不应报错: %v", err)
	}
	if !strings.Contains(dsn, "sslmode=disable") {
		t.Errorf("sslmode 空应回退 disable: %q", dsn)
	}
}

// TestPrefillNoPassword 密码永不进入 Prefill 序列化输出（脱敏一等公民断言）。
func TestPrefillNoPassword(t *testing.T) {
	dsn := "postgres://admin:s3cret-pw@10.0.0.5:5433/prod?sslmode=require"
	p, err := ParseForm(dsn)
	if err != nil {
		t.Fatalf("ParseForm: %v", err)
	}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if strings.Contains(string(data), "s3cret-pw") {
		t.Fatalf("Prefill JSON 泄露密码: %s", data)
	}
	if p.Host != "10.0.0.5" || p.Port != 5433 || p.DB != "prod" || p.User != "admin" || p.SSLMode != "require" {
		t.Errorf("预填拆解不符: %+v", p)
	}
	if !p.FromEnv || !p.HasPassword {
		t.Errorf("FromEnv/HasPassword 标志不符: %+v", p)
	}
}

// TestParseFormEmpty 空 DSN 返回空预填（FromEnv=false）。
func TestParseFormEmpty(t *testing.T) {
	p, err := ParseForm("")
	if err != nil || p.FromEnv {
		t.Errorf("空 DSN 应返回空预填: p=%+v err=%v", p, err)
	}
}

// TestMergePassword 表单密码留空且 env DSN 有密码时沿用；表单已填则不覆盖。
func TestMergePassword(t *testing.T) {
	envDSN := "postgres://u:envpw@h:5432/d?sslmode=disable"

	f := Form{Host: "h", Port: 5432, DB: "d", User: "u", SSLMode: "disable"}
	merged, used, err := MergePassword(envDSN, f)
	if err != nil || !used || merged.Password != "envpw" {
		t.Errorf("留空应沿用 env 密码: used=%v pw=%q err=%v", used, merged.Password, err)
	}

	f.Password = "manual"
	merged, used, err = MergePassword(envDSN, f)
	if err != nil || used || merged.Password != "manual" {
		t.Errorf("表单已填不应覆盖: used=%v pw=%q err=%v", used, merged.Password, err)
	}

	if _, used, err := MergePassword("", Form{}); err != nil || used {
		t.Errorf("env 为空时不应沿用: used=%v err=%v", used, err)
	}
}

// TestWriteEnvFile 落盘权限位 0600、目录 0700、内容含注释头、原子替换无残留 tmp。
func TestWriteEnvFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "hub.env")
	if err := WriteEnvFile(path, map[string]string{
		"GOMON_DATABASE_URL": "postgres://u:p@h:5432/d?sslmode=disable",
	}); err != nil {
		t.Fatalf("WriteEnvFile: %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("文件权限应为 0600，实际 %v", fi.Mode().Perm())
	}
	di, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Errorf("目录权限应为 0700，实际 %v", di.Mode().Perm())
	}
	data, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(data), "#") || !strings.Contains(string(data), "GOMON_DATABASE_URL=postgres://") {
		t.Errorf("文件内容不符: %q", data)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("临时文件应已被 rename 消费，残留 err=%v", err)
	}
}

// TestEnvFileExists 存在性判断（安装锁定依据）。
func TestEnvFileExists(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hub.env")
	if EnvFileExists(path) {
		t.Error("未创建前不应判定存在")
	}
	if err := os.WriteFile(path, []byte("A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !EnvFileExists(path) {
		t.Error("创建后应判定存在")
	}
}
