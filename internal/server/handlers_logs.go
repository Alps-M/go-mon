package server

import (
	"net/http"
	"strconv"
	"time"

	"go-mon/internal/storage"
)

// handleQueryLogs 查询日志（type=operation|agent，支持 action/event/search/since/limit 过滤）。
func (s *Server) handleQueryLogs(w http.ResponseWriter, r *http.Request) {
	logType := r.URL.Query().Get("type")
	action := r.URL.Query().Get("action")
	search := r.URL.Query().Get("search")
	limitStr := r.URL.Query().Get("limit")
	sinceStr := r.URL.Query().Get("since")

	limit := 200
	if v, err := strconv.Atoi(limitStr); err == nil && v > 0 && v <= 1000 {
		limit = v
	}
	var since time.Time
	if sinceStr != "" {
		if sec, err := strconv.ParseInt(sinceStr, 10, 64); err == nil {
			since = time.Unix(sec, 0)
		}
	}

	switch logType {
	case "agent":
		event := r.URL.Query().Get("action") // 复用 action 参数名作为 event 过滤
		logs, err := s.store.QueryAgentLogs(r.Context(), event, search, since, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "query agent logs failed")
			return
		}
		if logs == nil {
			logs = []storage.AgentLog{}
		}
		writeJSON(w, http.StatusOK, logs)
	default:
		logs, err := s.store.QueryOperationLogs(r.Context(), action, search, since, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "query operation logs failed")
			return
		}
		if logs == nil {
			logs = []storage.OperationLog{}
		}
		writeJSON(w, http.StatusOK, logs)
	}
}
