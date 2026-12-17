package setup

// setup.go：安装向导服务端。数据库不可用时 hub 以安装模式启动，仅提供本包
// Handler（向导静态页 + /api/setup/*）。安装完成后由 cmd/hub 继续正常启动
// 流程（热初始化），setup router 被 handler 切换器整体替换——API 物理下线。
import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"go-mon/internal/database"
)

// EnvKeyDSN 是落盘配置中的 DSN 变量名。
const EnvKeyDSN = "GOMON_DATABASE_URL"

// MinAdminPasswordLen 是向导设置的初始 admin 密码最小长度。
const MinAdminPasswordLen = 8

// InstallResult 是安装完成通知：main 以此继续正常启动（热初始化）。
// AdminPassword 仅在内存传递（不落盘、不日志）——账号落库即持久。
type InstallResult struct {
	DSN           string
	AdminPassword string
}

// Status 是向导状态接口的响应。Prefill 不含密码（脱敏断言见 dsn_test.go）。
type Status struct {
	Installed bool    `json:"installed"`
	FromEnv   bool    `json:"fromEnv"`
	Prefill   Prefill `json:"prefill"`
	LastError string  `json:"lastError,omitempty"`
}

// TestResult 是测试连接的响应；stage 标识失败环节（connect/auth/extension）。
type TestResult struct {
	OK    bool   `json:"ok"`
	Stage string `json:"stage,omitempty"`
	Error string `json:"error,omitempty"`
}

// Service 是安装向导状态机（collecting/testing → installing → done，不可逆）。
type Service struct {
	envDSN   string // 进程 env 中的 DSN（预填与密码沿用来源；可为空）
	envFile  string // 落盘路径（data/hub.env）
	logger   *slog.Logger
	limiter  *rateLimiter
	webFS    fs.FS

	mu        sync.Mutex
	installed bool
	lastError string
	done      chan InstallResult
}

// NewService 构造向导服务。envDSN 为进程已加载的 DSN（可能为空）；
// envFile 为配置落盘路径；webFS 为前端构建产物（/setup 页面来源）。
func NewService(envDSN, envFile string, webFS fs.FS, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{
		envDSN:  envDSN,
		envFile: envFile,
		logger:  logger,
		limiter: newRateLimiter(10, time.Minute),
		webFS:   webFS,
		done:    make(chan InstallResult, 1),
	}
}

// Done 返回安装完成通知通道（缓冲 1，main 等待其进入正常启动）。
func (s *Service) Done() <-chan InstallResult { return s.done }

// Status 返回当前向导状态（含 env 预填，脱敏）。
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	prefill, _ := ParseForm(s.envDSN)
	return Status{
		Installed: s.installed,
		FromEnv:   s.envDSN != "",
		Prefill:   prefill,
		LastError: s.lastError,
	}
}

// Test 测试数据库连接：Ping + 试建 timescaledb 扩展（事务回滚，不留痕）。
func (s *Service) Test(ctx context.Context, f Form) TestResult {
	dsn, stage, err := s.resolveDSN(f)
	if err != nil {
		return TestResult{Stage: stage, Error: err.Error()}
	}
	connCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := pgx.Connect(connCtx, dsn)
	if err != nil {
		return TestResult{Stage: classifyConnectError(err), Error: friendlyConnectError(err)}
	}
	defer conn.Close(ctx)
	if err := conn.Ping(connCtx); err != nil {
		return TestResult{Stage: classifyConnectError(err), Error: friendlyConnectError(err)}
	}
	// 扩展权限校验：事务内试建后回滚（无副作用；ha 镜像通常已预建，幂等成功）。
	tx, err := conn.Begin(connCtx)
	if err != nil {
		return TestResult{Stage: "connect", Error: err.Error()}
	}
	if _, err := tx.Exec(connCtx, `CREATE EXTENSION IF NOT EXISTS timescaledb`); err != nil {
		_ = tx.Rollback(connCtx)
		return TestResult{Stage: "extension", Error: fmt.Sprintf(
			"无法创建 timescaledb 扩展（需要超级用户或相应权限，镜像请使用 timescale/timescaledb:latest-pg18）: %v", err)}
	}
	_ = tx.Rollback(connCtx)
	return TestResult{OK: true}
}

// resolveDSN 合并表单与 env 密码后组装最终 DSN（密码仅内存存在）。
func (s *Service) resolveDSN(f Form) (string, string, error) {
	merged, _, err := MergePassword(s.envDSN, f)
	if err != nil {
		return "", "connect", err
	}
	dsn, err := BuildDSN(merged)
	if err != nil {
		return "", "connect", err
	}
	return dsn, "", nil
}

// Install 执行安装：迁移 → 配置落盘 → 状态 done → 通知 main 热初始化。
// admin 密码只在内存传递给 main（bootstrapAdmin 落库），不写任何文件。
func (s *Service) Install(ctx context.Context, f Form, adminPassword string) error {
	if len(adminPassword) < MinAdminPasswordLen {
		return fmt.Errorf("admin 密码至少 %d 位", MinAdminPasswordLen)
	}
	dsn, _, err := s.resolveDSN(f)
	if err != nil {
		return err
	}
	poolCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(poolCtx, dsn)
	if err != nil {
		return fmt.Errorf("连接失败: %w", err)
	}
	defer pool.Close()
	if err := pool.Ping(poolCtx); err != nil {
		return fmt.Errorf("连接失败: %w", err)
	}
	// 迁移幂等（schema_migrations 版本记账），对已初始化库无副作用。
	if err := database.Migrate(poolCtx, pool); err != nil {
		return fmt.Errorf("数据库迁移失败: %w", err)
	}
	if err := WriteEnvFile(s.envFile, map[string]string{EnvKeyDSN: dsn}); err != nil {
		return fmt.Errorf("写入配置文件 %s 失败: %w", s.envFile, err)
	}
	s.mu.Lock()
	s.installed = true
	s.lastError = ""
	s.mu.Unlock()
	s.logger.Info("setup: installed", "env_file", s.envFile)
	s.done <- InstallResult{DSN: dsn, AdminPassword: adminPassword}
	return nil
}

// Handler 装配安装模式路由：/api/setup/* + 向导静态页 + 其余 302 到 /setup。
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/setup/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.Status())
	})
	mux.HandleFunc("POST /api/setup/test", func(w http.ResponseWriter, r *http.Request) {
		if !s.guard(w, r) {
			return
		}
		var f Form
		if err := decodeJSON(r, &f); err != nil {
			writeJSON(w, http.StatusBadRequest, TestResult{Error: err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, s.Test(r.Context(), f))
	})
	mux.HandleFunc("POST /api/setup/install", func(w http.ResponseWriter, r *http.Request) {
		if !s.guard(w, r) {
			return
		}
		var req struct {
			Form
			AdminPassword string `json:"adminPassword"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := s.Install(r.Context(), req.Form, req.AdminPassword); err != nil {
			s.mu.Lock()
			s.lastError = err.Error()
			s.mu.Unlock()
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	// 静态页与兜底：/setup 与构建资产直接服务；其余路径 302 到 /setup。
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "setup" || strings.HasPrefix(p, "assets/") || strings.Contains(p, ".") {
			s.serveStatic(w, r, p)
			return
		}
		http.Redirect(w, r, "/setup", http.StatusFound)
	})
	return s.installGuard(mux)
}

// guard = CSRF + 限频（test/install 公开写接口；安装模式无会话体系，语义同
// internal/server 的自定义头方案——防护来自"跨站请求无法携带自定义头"）。
func (s *Service) guard(w http.ResponseWriter, r *http.Request) bool {
	if s.Status().Installed {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "setup already completed"})
		return false
	}
	if !strings.EqualFold(r.Header.Get("X-Requested-With"), "go-mon") {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "missing X-Requested-With header (CSRF protection)"})
		return false
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip == "" {
		ip = r.RemoteAddr
	}
	if !s.limiter.allow(ip) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many requests, retry later"})
		return false
	}
	return true
}

// installGuard 整体锁定：安装完成后全部 /api/setup/* 返回 404（双保险，
// handler 切换后本 router 已不可达，防御进程内兜底调用）。
func (s *Service) installGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/setup/") && s.Status().Installed {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "setup already completed"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// serveStatic 服务前端构建产物（/setup 路由与 hash 资产）。
// index.html no-cache；assets/ 一年 immutable（语义对齐 internal/server.spaHandler）。
func (s *Service) serveStatic(w http.ResponseWriter, r *http.Request, p string) {
	if s.webFS == nil {
		http.NotFound(w, r)
		return
	}
	if p == "setup" {
		p = "index.html"
	}
	data, err := fs.ReadFile(s.webFS, p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	switch {
	case p == "index.html":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	case strings.HasSuffix(p, ".js"):
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	case strings.HasSuffix(p, ".css"):
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	case strings.HasSuffix(p, ".svg"):
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	default:
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	_, _ = w.Write(data)
}

// classifyConnectError 将连接失败归类到 stage（auth/connect）。
func classifyConnectError(err error) string {
	msg := err.Error()
	if strings.Contains(msg, "password authentication failed") ||
		strings.Contains(msg, "authentication failed") ||
		strings.Contains(msg, "role") && strings.Contains(msg, "does not exist") {
		return "auth"
	}
	return "connect"
}

// friendlyConnectError 输出面向用户的中文错误（不暴露 DSN 内部细节）。
func friendlyConnectError(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "password authentication failed"):
		return "认证失败：用户名或密码错误"
	case strings.Contains(msg, "database") && strings.Contains(msg, "does not exist"):
		return "数据库不存在：请确认库名"
	case strings.Contains(msg, "does not exist") && strings.Contains(msg, "role"):
		return "用户不存在：请确认数据库用户"
	case strings.Contains(msg, "connect: connection refused"),
		strings.Contains(msg, "no such host"),
		strings.Contains(msg, "i/o timeout"),
		strings.Contains(msg, "connection timed out"):
		return "无法连接数据库主机：请确认地址、端口与防火墙"
	}
	return "连接失败: " + msg
}

// ---- 小工具 ----

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func decodeJSON(r *http.Request, v any) error {
	defer func() { _ = r.Body.Close() }()
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("请求体解析失败: %w", err)
	}
	return nil
}

// rateLimiter 是每 IP 滑动窗口限频器（内存实现，安装模式生命周期短，无过期回收需求——
// 窗口切片随允许请求滑动淘汰）。
type rateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	hits    map[string][]time.Time
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	return &rateLimiter{limit: limit, window: window, hits: map[string][]time.Time{}}
}

func (l *rateLimiter) allow(key string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	reqs := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if now.Sub(t) < l.window {
			reqs = append(reqs, t)
		}
	}
	if len(reqs) >= l.limit {
		l.hits[key] = reqs
		return false
	}
	l.hits[key] = append(reqs, now)
	return true
}
