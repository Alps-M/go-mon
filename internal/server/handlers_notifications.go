package server

import (
	"net/http"
	"strconv"
)

// handleGetNotifReadState 返回当前用户的通知已读/已清除水位线。
// last_read_log_id: 角标计数水位线（id > 此值才算未读）
// cleared_log_id: 显示水位线（id ≤ 此值不在面板显示）
func (s *Server) handleGetNotifReadState(w http.ResponseWriter, r *http.Request) {
	u := s.currentUsername(r)
	readId, _ := s.store.GetSetting(r.Context(), "notif:read_log_id:"+u)
	clearedId, _ := s.store.GetSetting(r.Context(), "notif:cleared_log_id:"+u)
	ri, _ := strconv.ParseInt(readId, 10, 64)
	ci, _ := strconv.ParseInt(clearedId, 10, 64)
	writeJSON(w, http.StatusOK, map[string]int64{
		"last_read_log_id": ri,
		"cleared_log_id":   ci,
	})
}

// handleSetNotifReadState 更新通知已读/已清除水位线。
// 请求体中只包含需要更新的字段，未提供的字段保持不变。
func (s *Server) handleSetNotifReadState(w http.ResponseWriter, r *http.Request) {
	var p struct {
		LastReadLogID *int64 `json:"last_read_log_id"`
		ClearedLogID  *int64 `json:"cleared_log_id"`
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}
	u := s.currentUsername(r)
	ctx := r.Context()
	if p.LastReadLogID != nil {
		_ = s.store.SetSetting(ctx, "notif:read_log_id:"+u, strconv.FormatInt(*p.LastReadLogID, 10))
	}
	if p.ClearedLogID != nil {
		_ = s.store.SetSetting(ctx, "notif:cleared_log_id:"+u, strconv.FormatInt(*p.ClearedLogID, 10))
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

