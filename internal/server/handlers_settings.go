package server

// handlers_settings.go：Web 设置页的全局开关端点（settings 表持久化）。
//
//	GET /api/settings/lldp → { enabled: bool }  全局 LLDP 邻居采集开关
//	PUT /api/settings/lldp → body { enabled: bool }
//
// 生效语义 = 全局开 && 设备开（devices.lldp_enabled）：
//   - 内置 agent：RunnerConfig.LLDPGate 每轮轮询前查 settings，整轮跳过；
//   - 远程 agent：计划无法即时感知全局开关，由 ingest SubmitNeighbors 兜底丢弃上报。
import (
	"net/http"

	"go-mon/internal/storage"
)

// handleGetLLDPSetting 返回全局 LLDP 采集开关状态（键不存在 = 开启）。
func (s *Server) handleGetLLDPSetting(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{
		"enabled": s.store.LLDPPollingEnabled(r.Context()),
	})
}

// handleUpdateLLDPSetting 持久化全局 LLDP 采集开关。
func (s *Server) handleUpdateLLDPSetting(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled *bool `json:"enabled"`
	}
	if err := jsonDecode(r, &req); err != nil || req.Enabled == nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	value := "false"
	if *req.Enabled {
		value = "true"
	}
	if err := s.store.SetSetting(r.Context(), storage.SettingLLDPPolling, value); err != nil {
		writeError(w, http.StatusInternalServerError, "save lldp setting failed")
		return
	}
	s.logger.Info("server: lldp polling setting updated", "enabled", *req.Enabled,
		"by", s.currentUsername(r))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "enabled": *req.Enabled})
}
