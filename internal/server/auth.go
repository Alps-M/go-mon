package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"os"
	"strings"
	"io"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/bcrypt"

	"go-mon/internal/authz"
	"go-mon/internal/storage"
)

// 会话参数。
const (
	sessionCookieName = "go-mon_session"
	sessionSettingKey = "session_key"
)

// sessionTTL 会话有效期（审计 L-4：默认 24 小时，GOMON_SESSION_TTL_HOURS 可覆盖，
// 例：=168 恢复 7 天、=720 内网长期场景）。init 解析失败回退默认。
var sessionTTL = 24 * time.Hour

func init() {
	if v := os.Getenv("GOMON_SESSION_TTL_HOURS"); v != "" {
		if hours, err := strconv.Atoi(v); err == nil && hours > 0 && hours <= 24*30 {
			sessionTTL = time.Duration(hours) * time.Hour
		}
	}
}

// sessionManager 签发与校验 HMAC 签名的会话 cookie。
type sessionManager struct {
	store *storage.Store
	key   []byte
}

// newSessionManager 装载会话签名密钥：环境变量覆盖 → settings 表 → 新生成入库。
func newSessionManager(store *storage.Store) (*sessionManager, error) {
	key, err := store.GetSetting(context.Background(), sessionSettingKey)
	if errors.Is(err, storage.ErrNotFound) {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return nil, fmt.Errorf("server: generate session key: %w", err)
		}
		key = hex.EncodeToString(raw)
		if err := store.SetSetting(context.Background(), sessionSettingKey, key); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	decoded, err := hex.DecodeString(key)
	if err != nil || len(decoded) < 32 {
		return nil, fmt.Errorf("server: stored session key invalid")
	}
	return &sessionManager{store: store, key: decoded}, nil
}

// issue 签发会话 token："<uid>:<expiry>:<epoch>:<hmac>"。
// 签名绑定用户的会话代数 epoch（整改 E-1）：改密/禁用/角色变更自增 epoch 后，
// 旧 token 签名中的 epoch 与服务端当前值不一致，立即全部失效。
func (m *sessionManager) issue(ctx context.Context, userID int64, now time.Time) (string, error) {
	epoch, err := m.store.GetUserSessionEpoch(ctx, userID)
	if err != nil {
		return "", fmt.Errorf("server: load session epoch: %w", err)
	}
	expiry := now.Add(sessionTTL).Unix()
	payload := fmt.Sprintf("%d:%d:%d", userID, expiry, epoch)
	mac := m.sign(payload)
	return fmt.Sprintf("%s:%s", payload, mac), nil
}

func (m *sessionManager) sign(payload string) string {
	mac := hmac.New(sha256.New, m.key)
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// validate 校验 token 并返回 userID：HMAC 签名 → 有效期 → 会话代数比对。
// epoch 比对需要查库（顺带覆盖"用户已删除但 token 未过期"的存量失效场景）；
// 查库失败按无效处理（宁可要求重新登录，不放行无法核实的会话）。
func (m *sessionManager) validate(ctx context.Context, token string, now time.Time) (int64, bool) {
	var userID int64
	var exp int64
	var epoch int64
	var mac string
	if _, err := fmt.Sscanf(token, "%d:%d:%d:%s", &userID, &exp, &epoch, &mac); err != nil {
		return 0, false
	}
	payload := fmt.Sprintf("%d:%d:%d", userID, exp, epoch)
	if !hmac.Equal([]byte(m.sign(payload)), []byte(mac)) {
		return 0, false
	}
	if now.Unix() >= exp {
		return 0, false
	}
	current, err := m.store.GetUserSessionEpoch(ctx, userID)
	if err != nil || current != epoch {
		return 0, false
	}
	return userID, true
}

// setSessionCookie / clearSessionCookie 操作登录 cookie。
// Secure 标志（审计 H-3）：请求经 TLS（r.TLS 非空或 X-Forwarded-Proto=https）时置位，
// 防止 cookie 经明文链路外泄；HTTP 内网部署不受影响。
func (m *sessionManager) setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   requestIsTLS(r),
		MaxAge:   int(sessionTTL.Seconds()),
	})
}

func (m *sessionManager) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

// loginPayload 是登录请求体。
type loginPayload struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// handleLogin 校验用户名密码并签发会话 cookie。
// 暴力破解防护（审计 H-1）：用户名+来源IP 维度，连续 5 次失败锁 15 分钟。
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var p loginPayload
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	limKey := p.Username + "|" + clientIP(r)
	now := time.Now()
	if locked, wait := s.loginLim.locked(limKey, now); locked {
		writeError(w, http.StatusTooManyRequests,
			"登录失败次数过多，已临时锁定（约 "+fmt.Sprintf("%.0f", wait.Minutes())+" 分钟后自动解锁）")
		return
	}
	fail := func() {
		if lockWait := s.loginLim.recordFailure(limKey, now); lockWait > 0 {
			s.store.LogOperation(r.Context(), p.Username, "login_locked", "auth", "",
				"too many failed logins, locked 15m", r.RemoteAddr)
		}
	}
	user, err := s.store.GetUserByUsername(r.Context(), p.Username)
	if errors.Is(err, storage.ErrNotFound) {
		fail()
		writeError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "query user failed")
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(p.Password)); err != nil {
		fail()
		writeError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	// 禁用/锁定账号拒绝登录（RBAC：用户管理置 disabled 即踢下线）。
	if user.Disabled {
		writeError(w, http.StatusForbidden, "account disabled")
		return
	}
	s.loginLim.recordSuccess(limKey)
	go s.loginLim.gc(time.Now())
	token, err := s.sessions.issue(r.Context(), user.ID, time.Now())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "issue session failed")
		return
	}
	s.sessions.setSessionCookie(w, r, token)
	s.store.LogOperation(r.Context(), user.Username, "login", "auth", "", "user logged in", r.RemoteAddr)
	writeJSON(w, http.StatusOK, map[string]string{"username": user.Username})
}

// handleLogout 清除会话 cookie。
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.sessions.clearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleMe 返回当前登录用户信息（含角色与权限集，前端导航/按钮显隐驱动）。
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	u, ok := authz.FromContext(r.Context())
	if !ok {
		// 兼容：未过 requireAuth 的调用路径（登录页探测）只回基础信息
		writeJSON(w, http.StatusOK, map[string]any{"user_id": userIDFrom(r.Context()), "username": s.currentUsername(r)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id":     u.UserID,
		"username":    u.Username,
		"role":        u.Role,
		"permissions": u.Permissions,
		"scope_mode":  u.ScopeMode,
	})
}

// currentUsername 由上下文中的用户 ID 反查用户名（不存在返回空串）。
func (s *Server) currentUsername(r *http.Request) string {
	id := userIDFrom(r.Context())
	if id <= 0 {
		return ""
	}
	var name string
	err := s.store.Pool().QueryRow(r.Context(),
		`SELECT username FROM users WHERE id = $1`, id).Scan(&name)
	if err != nil {
		return ""
	}
	return name
}

// passwordPayload 是修改密码的请求体。
type passwordPayload struct {
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

// handlePassword 修改当前用户密码：校验旧密码，新密码至少 8 位。
func (s *Server) handlePassword(w http.ResponseWriter, r *http.Request) {
	var p passwordPayload
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(p.NewPassword) < 8 {
		writeError(w, http.StatusBadRequest, "new password must be at least 8 characters")
		return
	}
	id := userIDFrom(r.Context())
	if id <= 0 {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var hash string
	err := s.store.Pool().QueryRow(r.Context(),
		`SELECT password_hash FROM users WHERE id = $1`, id).Scan(&hash)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load user failed")
		return
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(p.OldPassword)); err != nil {
		writeError(w, http.StatusBadRequest, "old password is incorrect")
		return
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte(p.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "hash password failed")
		return
	}
	// 改密同时自增会话代数：全部旧会话（含其他浏览器/设备）立即失效，需重新登录。
	if _, err := s.store.Pool().Exec(r.Context(),
		`UPDATE users SET password_hash = $2, session_epoch = session_epoch + 1 WHERE id = $1`, id, string(newHash)); err != nil {
		writeError(w, http.StatusInternalServerError, "update password failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// sessionUserIDKey 是认证中间件写入上下文的用户 ID 键。
type ctxKey int

const sessionUserIDKey ctxKey = 1

func userIDFrom(ctx context.Context) int64 {
	id, _ := ctx.Value(sessionUserIDKey).(int64)
	return id
}

// requireAuth 校验会话 cookie，通过后注入用户 ID。
func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookieName)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		userID, ok := s.sessions.validate(r.Context(), cookie.Value, time.Now())
		if !ok {
			writeError(w, http.StatusUnauthorized, "session invalid or expired")
			return
		}
		// 加载角色与数据面授权（功能层 RBAC + 数据面 scope）。
		// 30s TTL 缓存（整改 C-2，usercache.go）：撤销即时性由 E-1 epoch 保证（epoch 不缓存）。
		now := time.Now()
		ua, scopeIDs, cacheOK := func() (storage.UserAccess, []int64, bool) {
			if e, ok := s.uaCache.get(userID, now); ok {
				return e.ua, e.scopeIDs, true
			}
			cua, err := s.store.LoadUserAccess(r.Context(), userID)
			if err != nil {
				return cua, nil, false
			}
			ids := s.computeScopeIDs(r.Context(), cua)
			s.uaCache.put(userID, cachedAccess{ua: cua, scopeIDs: ids}, now)
			return cua, ids, false
		}()
		if !cacheOK && ua.UserID == 0 {
			writeError(w, http.StatusUnauthorized, "session invalid or expired")
			return
		}
		if ua.Disabled {
			writeError(w, http.StatusForbidden, "account disabled")
			return
		}
		uc := authz.UserContext{
			UserID:        userID,
			Username:      ua.Username,
			Role:          ua.Role,
			Permissions:   ua.Permissions,
			ScopeMode:     ua.ScopeMode,
			ScopeGroups:   ua.ScopeGroups,
			ScopeDeviceIDs: scopeIDs,
		}
		ctx := authz.WithContext(r.Context(), uc)
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, sessionUserIDKey, userID)))
	})
}

// computeScopeIDs 计算用户可见设备 ID 集（admin 为 nil=全部；失败返回 nil 并留痕，
// 退回与原实现一致的不限制行为——由 RBAC 功能层兜底，数据面宽松一拍可接受）。
func (s *Server) computeScopeIDs(ctx context.Context, ua storage.UserAccess) []int64 {
	if ua.Role == "admin" {
		return nil
	}
	allDev, derr := s.store.ListDevices(ctx)
	if derr != nil {
		s.logger.Warn("authz: scope list devices failed", "err", derr)
		return nil
	}
	scope, serr := s.store.ComputeDeviceScope(ctx, ua, allDev)
	if serr != nil {
		s.logger.Warn("authz: scope compute failed", "err", serr)
		return nil
	}
	if scope.AllDevices {
		s.logger.Warn("authz: scope computed as ALL for groups-mode user", "user", ua.Username)
		return nil
	}
	ids := make([]int64, 0, len(scope.AllowDevices))
	for did := range scope.AllowDevices {
		ids = append(ids, did)
	}
	s.logger.Info("authz: scope computed", "user", ua.Username, "allow", ids)
	return ids
}

// jsonDecode 解码 JSON 请求体并限制大小。
func jsonDecode(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	return dec.Decode(dst)
}

// chiURLParam 提取路径参数。
func chiURLParam(r *http.Request, key string) string { return chi.URLParam(r, key) }

// clientIP 提取来源 IP（RealIP 中间件已解析 X-Forwarded-For）。
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// requestIsTLS 判定请求是否经 TLS（直连 TLS 或反代 X-Forwarded-Proto=https）。
func requestIsTLS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}
