// Package setup 实现 hub 安装向导：数据库连接测试、安装（迁移 + 配置落盘）
// 与安装模式 HTTP 服务。安装完成后由 cmd/hub 原位切换到正式服务（热初始化）。
package setup

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Form 是向导表单提交的数据库连接信息（密码字段仅内存传递，禁止序列化输出）。
type Form struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	DB       string `json:"db"`
	User     string `json:"user"`
	Password string `json:"password"` // 不回显、不日志、不写盘（写盘只写 DSN）
	SSLMode  string `json:"sslmode"`
}

// Prefill 是向导表单的预填信息：由环境变量 DSN 脱敏拆解而来，永不含密码。
type Prefill struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	DB       string `json:"db"`
	User     string `json:"user"`
	SSLMode  string `json:"sslmode"`
	FromEnv  bool   `json:"fromEnv"`  // DSN 来自环境变量（表单提示「密码已读取，留空沿用」）
	HasPassword bool `json:"hasPassword"` // env DSN 是否携带密码（决定留空是否可沿用）
}

// 默认表单值（与 README 部署示例一致，仅作向导 UI 兜底，不再隐式注入连接）。
const (
	defaultHost    = "127.0.0.1"
	defaultPort    = 5432
	defaultDB      = "go-mon"
	defaultUser    = "go-mon"
	defaultSSLMode = "disable"
)

// DefaultForm 返回空表单的默认值（env 无 DSN 可预填时使用）。
func DefaultForm() Form {
	return Form{Host: defaultHost, Port: defaultPort, DB: defaultDB, User: defaultUser, SSLMode: defaultSSLMode}
}

// ParseForm 将 env 中的 DSN 拆解为预填结构（密码不出现在 Prefill）。
func ParseForm(dsn string) (Prefill, error) {
	p := Prefill{FromEnv: dsn != ""}
	if dsn == "" {
		return p, nil
	}
	u, err := url.Parse(strings.TrimSpace(dsn))
	if err != nil {
		return p, fmt.Errorf("setup: parse dsn: %w", err)
	}
	p.Host = u.Hostname()
	p.DB = strings.TrimPrefix(u.Path, "/")
	p.SSLMode = u.Query().Get("sslmode")
	if u.Port() != "" {
		n, err := strconv.Atoi(u.Port())
		if err != nil {
			return p, fmt.Errorf("setup: parse dsn port: %w", err)
		}
		p.Port = n
	}
	if u.User != nil {
		p.User = u.User.Username()
		_, hasPW := u.User.Password()
		p.HasPassword = hasPW
	}
	return p, nil
}

// BuildDSN 由表单组装 PostgreSQL 连接串。密码经 URL 转义（含 @ / : 等特殊字符安全）。
// password 为空时不含凭据段（沿用 env 密码的场景由调用方合并后再调用一次）。
func BuildDSN(f Form) (string, error) {
	if strings.TrimSpace(f.Host) == "" {
		return "", fmt.Errorf("setup: host is required")
	}
	if f.Port <= 0 || f.Port > 65535 {
		return "", fmt.Errorf("setup: invalid port %d", f.Port)
	}
	if strings.TrimSpace(f.DB) == "" {
		return "", fmt.Errorf("setup: database name is required")
	}
	if strings.TrimSpace(f.User) == "" {
		return "", fmt.Errorf("setup: user is required")
	}
	ssl := f.SSLMode
	if ssl == "" {
		ssl = defaultSSLMode
	}
	switch ssl {
	case "disable", "prefer", "require", "verify-ca", "verify-full":
	default:
		return "", fmt.Errorf("setup: invalid sslmode %q", ssl)
	}
	u := url.URL{
		Scheme: "postgres",
		Host:   f.Host + ":" + strconv.Itoa(f.Port),
		Path:   "/" + f.DB,
	}
	if f.Password != "" {
		u.User = url.UserPassword(f.User, f.Password)
	} else {
		u.User = url.User(f.User)
	}
	q := url.Values{}
	q.Set("sslmode", ssl)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// MergePassword 将 env DSN 中的密码合并进表单（表单密码留空 + env 有密码时沿用）。
// 合并结果仅存在于内存 DSN，不回传前端。
func MergePassword(envDSN string, f Form) (Form, bool, error) {
	if f.Password != "" {
		return f, false, nil
	}
	if envDSN == "" {
		return f, false, nil
	}
	u, err := url.Parse(strings.TrimSpace(envDSN))
	if err != nil {
		return f, false, fmt.Errorf("setup: parse env dsn: %w", err)
	}
	if u.User == nil {
		return f, false, nil
	}
	if pw, ok := u.User.Password(); ok {
		f.Password = pw
		return f, true, nil
	}
	return f, false, nil
}
