package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"go-mon/internal/domain"
	"go-mon/internal/storage"
)

// handleDashboard 返回总览页统计快照（设备/agent/告警计数 + 严重度分布 + 最近告警）。
func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	stats, err := s.store.GetDashboardStats(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "dashboard stats failed")
		return
	}
	if stats.RecentEvents == nil {
		stats.RecentEvents = []domain.AlertEventNamed{}
	}
	if stats.AlertBySeverity == nil {
		stats.AlertBySeverity = map[string]int64{}
	}
	writeJSON(w, http.StatusOK, stats)
}

// handleAvailability 返回设备可用性统计（窗口 = 最近 hours 小时，缺省 24）。
func (s *Server) handleAvailability(w http.ResponseWriter, r *http.Request) {
	hours := 24
	if v := r.URL.Query().Get("hours"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 || n > 24*365 {
			writeError(w, http.StatusBadRequest, "invalid hours (1-8760)")
			return
		}
		hours = n
	}
	to := time.Now()
	from := to.Add(-time.Duration(hours) * time.Hour)
	stats, err := s.store.AvailabilityStats(r.Context(), from, to)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "availability stats failed")
		return
	}
	// 数据面过滤（scope=groups 的用户只见授权设备的统计）。
	if set, limited := scopeDeviceSet(r); limited {
		filtered := stats[:0]
		for _, st := range stats {
			if set[st.DeviceID] {
				filtered = append(filtered, st)
			}
		}
		stats = filtered
	}
	if stats == nil {
		stats = []domain.AvailabilityStat{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"hours": hours,
		"from":  from,
		"to":    to,
		"items": stats,
	})
}

// dashLayoutKey 总览页布局的 per-user settings key（沿用 notif:*:<username> 惯例）。
func dashLayoutKey(u string) string { return "dash:layout:" + u }

// screenLayoutTarget 解析布局请求的 ?screen= 参数：非法格式返回 false（400）；
// 无参数回退旧 key（ok=true, screenID=""）。screenID 非空时额外校验该屏存在。
func (s *Server) screenLayoutTarget(w http.ResponseWriter, r *http.Request) (key string, ok bool) {
	id, valid := resolveScreenParam(r)
	if !valid {
		writeError(w, http.StatusBadRequest, "invalid screen param")
		return "", false
	}
	if id == "" {
		return dashLayoutKey(s.currentUsername(r)), true
	}
	u := s.currentUsername(r)
	items, err := s.loadScreens(r.Context(), u)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "get layout failed")
		return "", false
	}
	for _, it := range items {
		if it.ID == id {
			return dashScreenLayoutKey(u, id), true
		}
	}
	writeError(w, http.StatusNotFound, "screen not found")
	return "", false
}

// handleGetDashboardLayout 返回当前用户的总览页自定义布局；未自定义时返回 null（前端用默认布局）。
// 可选 ?screen=<id>：读取指定大屏的布局。
func (s *Server) handleGetDashboardLayout(w http.ResponseWriter, r *http.Request) {
	key, ok := s.screenLayoutTarget(w, r)
	if !ok {
		return
	}
	v, err := s.store.GetSetting(r.Context(), key)
	if errors.Is(err, storage.ErrNotFound) {
		writeJSON(w, http.StatusOK, nil)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "get layout failed")
		return
	}
	writeJSON(w, http.StatusOK, json.RawMessage(v))
}

// handleSaveDashboardLayout 保存当前用户的总览页自定义布局（JSON 数组，上限 64KB）。
// 可选 ?screen=<id>：保存到指定大屏。
func (s *Server) handleSaveDashboardLayout(w http.ResponseWriter, r *http.Request) {
	key, ok := s.screenLayoutTarget(w, r)
	if !ok {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read body failed")
		return
	}
	if len(body) > 64<<10 {
		writeError(w, http.StatusBadRequest, "layout too large (max 64KB)")
		return
	}
	if !json.Valid(body) {
		writeError(w, http.StatusBadRequest, "layout must be valid JSON")
		return
	}
	if err := s.store.SetSetting(r.Context(), key, string(body)); err != nil {
		writeError(w, http.StatusInternalServerError, "save layout failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---------- 多大屏（Multi-Screen）管理 ----------
// 屏列表存 dash:screens:<user>（JSON 数组），每屏布局存独立 key dash:layout:<user>:scr:<id>；
// 无 screen 参数的布局请求回退旧单屏 key，保证回滚安全。

// dashScreen 单个大屏的元数据（布局本体存独立 settings key）。
type dashScreen struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// BG 背景动效 key（总览页沉浸式背景，空 = 默认星云光斑）
	BG string `json:"bg,omitempty"`
	// Glass 卡片面板不透明度 0-1（总览页毛玻璃卡片底色，0 = 默认跟随主题）
	Glass float64 `json:"glass,omitempty"`
}

// bgFxRe 背景动效 key 白名单（与前端 BG_FX_OPTIONS 对应）。
var bgFxRe = regexp.MustCompile(`^(none|aurora|network|pulse|sweep|mesh|stars)$`)

// screenIDRe 屏 ID 白名单：字母/数字/下划线/中划线，1~32 位（防 key 注入与路径歧义）。
var screenIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

func dashScreensKey(u string) string          { return "dash:screens:" + u }
func dashScreenLayoutKey(u, id string) string { return "dash:layout:" + u + ":scr:" + id }

// genScreenID 生成屏幕 ID：s + 纳秒时间戳 base36（同进程内唯一足够，带 s 前缀便于肉眼识别）。
func genScreenID() string { return "s" + strconv.FormatInt(time.Now().UnixNano(), 36) }

// sanitizeScreenName 清洗大屏名称：去首尾空白，1~50 字符（rune 计）。
func sanitizeScreenName(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if v == "" || len([]rune(v)) > 50 {
		return "", false
	}
	return v, true
}

// loadScreens 读取当前用户的大屏列表；不存在时惰性迁移：新建默认屏「默认大屏」，
// 并把旧单屏布局（dash:layout:<u>，若存在）拷贝到新屏布局 key——旧 key 保留，回滚安全。
func (s *Server) loadScreens(ctx context.Context, u string) ([]dashScreen, error) {
	v, err := s.store.GetSetting(ctx, dashScreensKey(u))
	if errors.Is(err, storage.ErrNotFound) {
		// 惰性迁移：默认屏 + 旧布局拷贝
		def := dashScreen{ID: genScreenID(), Name: "默认大屏"}
		old, oerr := s.store.GetSetting(ctx, dashLayoutKey(u))
		if oerr == nil {
			_ = s.store.SetSetting(ctx, dashScreenLayoutKey(u, def.ID), old)
		}
		items := []dashScreen{def}
		b, _ := json.Marshal(items)
		if err := s.store.SetSetting(ctx, dashScreensKey(u), string(b)); err != nil {
			return nil, err
		}
		return items, nil
	}
	if err != nil {
		return nil, err
	}
	var items []dashScreen
	if err := json.Unmarshal([]byte(v), &items); err != nil {
		return nil, fmt.Errorf("parse screens %q: %w", dashScreensKey(u), err)
	}
	return items, nil
}

// saveScreens 覆写当前用户的大屏列表。
func (s *Server) saveScreens(ctx context.Context, u string, items []dashScreen) error {
	b, err := json.Marshal(items)
	if err != nil {
		return err
	}
	return s.store.SetSetting(ctx, dashScreensKey(u), string(b))
}

// resolveScreenParam 校验 ?screen= 参数：空则回退旧单屏 key（返回空串），非法格式报错。
func resolveScreenParam(r *http.Request) (string, bool) {
	id := r.URL.Query().Get("screen")
	if id == "" {
		return "", true
	}
	if !screenIDRe.MatchString(id) {
		return "", false
	}
	return id, true
}

// handleListDashboardScreens 返回当前用户的大屏列表（首次访问自动迁移出默认屏）。
func (s *Server) handleListDashboardScreens(w http.ResponseWriter, r *http.Request) {
	u := s.currentUsername(r)
	items, err := s.loadScreens(r.Context(), u)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list screens failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// handleCreateDashboardScreen 新建大屏（空布局），body 可带 name。
func (s *Server) handleCreateDashboardScreen(w http.ResponseWriter, r *http.Request) {
	u := s.currentUsername(r)
	name := ""
	if body, err := io.ReadAll(io.LimitReader(r.Body, 1024)); err == nil && len(body) > 0 {
		var req struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(body, &req) == nil {
			name = req.Name
		}
	}
	if name == "" {
		// 未指定名称时自动命名「大屏 N」
		items, err := s.loadScreens(r.Context(), u)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "create screen failed")
			return
		}
		name = fmt.Sprintf("大屏 %d", len(items)+1)
	}
	name, ok := sanitizeScreenName(name)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid name (1-50 chars)")
		return
	}
	items, err := s.loadScreens(r.Context(), u)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "create screen failed")
		return
	}
	if len(items) >= 20 {
		writeError(w, http.StatusBadRequest, "too many screens (max 20)")
		return
	}
	sc := dashScreen{ID: genScreenID(), Name: name}
	items = append(items, sc)
	if err := s.saveScreens(r.Context(), u, items); err != nil {
		writeError(w, http.StatusInternalServerError, "create screen failed")
		return
	}
	writeJSON(w, http.StatusOK, sc)
}

// handleRenameDashboardScreen 更新指定大屏（重命名 / 切换背景动效 / 卡片透明度，
// name、bg、glass 至少一项）。
func (s *Server) handleRenameDashboardScreen(w http.ResponseWriter, r *http.Request) {
	u := s.currentUsername(r)
	id := chi.URLParam(r, "id")
	if !screenIDRe.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid screen id")
		return
	}
	var req struct {
		Name  string   `json:"name"`
		BG    string   `json:"bg"`
		Glass *float64 `json:"glass"` // 指针区分「未传」与「传 0」（0 = 重置为跟随主题）
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1024))
	if err != nil || json.Unmarshal(body, &req) != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	if req.Name == "" && req.BG == "" && req.Glass == nil {
		writeError(w, http.StatusBadRequest, "name, bg or glass required")
		return
	}
	if req.Name != "" {
		name, ok := sanitizeScreenName(req.Name)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid name (1-50 chars)")
			return
		}
		req.Name = name
	}
	if req.BG != "" && !bgFxRe.MatchString(req.BG) {
		writeError(w, http.StatusBadRequest, "invalid bg effect")
		return
	}
	if req.Glass != nil && (*req.Glass < 0 || *req.Glass > 1) {
		writeError(w, http.StatusBadRequest, "invalid glass (0-1)")
		return
	}
	items, err := s.loadScreens(r.Context(), u)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "rename screen failed")
		return
	}
	found := false
	for i := range items {
		if items[i].ID == id {
			if req.Name != "" {
				items[i].Name = req.Name
			}
			if req.BG != "" {
				items[i].BG = req.BG
			}
			if req.Glass != nil {
				items[i].Glass = *req.Glass
			}
			found = true
			break
		}
	}
	if !found {
		writeError(w, http.StatusNotFound, "screen not found")
		return
	}
	if err := s.saveScreens(r.Context(), u, items); err != nil {
		writeError(w, http.StatusInternalServerError, "rename screen failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleDeleteDashboardScreen 删除指定大屏（连同其布局）；至少保留一块屏。
func (s *Server) handleDeleteDashboardScreen(w http.ResponseWriter, r *http.Request) {
	u := s.currentUsername(r)
	id := chi.URLParam(r, "id")
	if !screenIDRe.MatchString(id) {
		writeError(w, http.StatusBadRequest, "invalid screen id")
		return
	}
	items, err := s.loadScreens(r.Context(), u)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "delete screen failed")
		return
	}
	if len(items) <= 1 {
		writeError(w, http.StatusBadRequest, "at least one screen required")
		return
	}
	idx := -1
	for i := range items {
		if items[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		writeError(w, http.StatusNotFound, "screen not found")
		return
	}
	items = append(items[:idx], items[idx+1:]...)
	if err := s.saveScreens(r.Context(), u, items); err != nil {
		writeError(w, http.StatusInternalServerError, "delete screen failed")
		return
	}
	_ = s.store.DeleteSetting(r.Context(), dashScreenLayoutKey(u, id))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
