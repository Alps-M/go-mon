package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"go-mon/internal/storage"
)

// handleCreateAgent 注册远程 agent 并签发一次性接入令牌。
// 令牌明文仅在本响应中出现一次，库中只存哈希。
func (s *Server) handleCreateAgent(w http.ResponseWriter, r *http.Request) {
	var p struct {
		Name   string `json:"name"`
		Region string `json:"region"`
	}
	if err := jsonDecode(r, &p); err != nil || p.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		writeError(w, http.StatusInternalServerError, "generate token failed")
		return
	}
	token := hex.EncodeToString(raw)
	sum := sha256Hex(token)

	id, err := s.store.CreateAgent(r.Context(), p.Name, p.Region, sum)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "create agent failed")
		return
	}
	// 新 agent 可能有待下发的设备（先建设备后建 agent 的场景）。
	s.agentHub.BroadcastPlans()
	s.store.LogOperation(r.Context(), s.currentUsername(r), "create", "agent", strconv.FormatInt(id, 10), "registered agent "+p.Name, r.RemoteAddr)
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "token": token})
}

// handleDeleteAgent 删除远程 agent；仍有设备挂载时返回 409。
func (s *Server) handleDeleteAgent(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid agent id")
		return
	}
	// 先取 agent 名字用于审计（删除后行不复存在），失败不阻断删除。
	var agentName string
	if a, ferr := s.store.GetAgentByID(r.Context(), id); ferr == nil {
		agentName = a.Name
	}
	err = s.store.DeleteAgent(r.Context(), id)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, "agent not found")
	case err != nil:
		writeError(w, http.StatusConflict, err.Error())
	default:
		s.store.LogOperation(r.Context(), s.currentUsername(r), "delete", "agent",
			strconv.FormatInt(id, 10), "deleted agent "+agentName, r.RemoteAddr)
		s.agentHub.BroadcastPlans()
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

// sha256Hex 计算十六进制 SHA-256（agent 令牌为 24 字节高熵随机数，快速哈希足够）。
func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// handleUpdateAgent 保存 agent 页“编辑”表单：区域说明（仅远程 agent 生效）、
// 主机自监控开关与采集间隔（两类 agent 皆可改）。
// 保存后立即经 MsgHostCtl 把最新配置推给在线 agent（离线时重连握手自动对齐）。
func (s *Server) handleUpdateAgent(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid agent id")
		return
	}
	var p struct {
		Region          *string `json:"region"`
		HostMonitor     *bool   `json:"host_monitor"`
		HostIntervalSec *int    `json:"host_interval_sec"`
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	a, err := s.store.GetAgentByID(r.Context(), id)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "agent not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load agent failed")
		return
	}
	// 默认沿用现有值；间隔合法区 0~86400（0 = 沿用全局默认）。
	region := a.Region
	hostMonitor := a.HostMonitor
	interval := a.HostIntervalSec
	if p.Region != nil {
		region = strings.TrimSpace(*p.Region)
	}
	if p.HostMonitor != nil {
		hostMonitor = *p.HostMonitor
	}
	if p.HostIntervalSec != nil {
		interval = *p.HostIntervalSec
		if interval < 0 || interval > 86400 {
			writeError(w, http.StatusBadRequest, "host_interval_sec must be within 0..86400 (0 = default)")
			return
		}
	}
	if err := s.store.UpdateAgentConfig(r.Context(), id, region, hostMonitor, interval); err != nil {
		writeError(w, http.StatusInternalServerError, "update agent failed")
		return
	}
	// 开关/间隔变化：即时下发 ctl（在线时）；离线 agent 由重连握手对齐。
	// 关闭时 host 设备同步置 unknown；内置 agent 无连接，watcher 循环拾取。
	s.agentHub.NotifyHostConfig(r.Context(), id, hostMonitor, interval)
	s.store.LogOperation(r.Context(), s.currentUsername(r), "update", "agent",
		strconv.FormatInt(id, 10),
		fmt.Sprintf("agent %s host_monitor=%v interval=%ds", a.Name, hostMonitor, interval),
		r.RemoteAddr)
	updated, err := s.store.GetAgentByID(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	writeJSON(w, http.StatusOK, updated)
}
