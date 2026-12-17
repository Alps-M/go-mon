package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"go-mon/internal/discovery"
	"go-mon/internal/proto"
)

// handleDiscover 启动网段发现任务（异步）：
// agent_id>0 → 通过远程 agent 扫描；agent_id=0 → hub 内置扫描。
// 返回 task_ids，前端通过 GET /api/discover/progress/{taskID} 轮询进度与结果，
// 刷新页面后经 GET /api/discover/tasks 恢复任务列表。
// timeout_ms 为单 IP 探测超时（毫秒），0 使用全局默认值。
func (s *Server) handleDiscover(w http.ResponseWriter, r *http.Request) {
	var p struct {
		AgentID   int64  `json:"agent_id"`
		Target    string `json:"target"`
		Community string `json:"community"`
		Port      int    `json:"port"`
		TimeoutMS int    `json:"timeout_ms"`
	}
	if err := jsonDecode(r, &p); err != nil || p.Target == "" {
		writeError(w, http.StatusBadRequest, "target is required (CIDR, IP range, or single IP)")
		return
	}
	if p.TimeoutMS <= 0 {
		p.TimeoutMS = s.agentCfg.DiscoveryProbeTimeoutMS
	}
	if p.TimeoutMS < 100 || p.TimeoutMS > 10000 {
		writeError(w, http.StatusBadRequest, "timeout_ms must be between 100 and 10000")
		return
	}

	targets := parseTargets(p.Target)
	if len(targets) == 0 {
		writeError(w, http.StatusBadRequest, "invalid target format (use CIDR, IP range, or single IP, comma-separated)")
		return
	}

	// 每个目标创建一个子任务，返回 task_ids 列表
	taskIDs := []string{}
	for _, cidr := range targets {
		tid := newDiscoverTaskID()
		taskIDs = append(taskIDs, tid)
		s.store.LogOperation(r.Context(), s.currentUsername(r), "discover", "network", cidr,
			fmt.Sprintf("discovery started on %s via %s (probe timeout %dms)", cidr, agentLabel(p.AgentID), p.TimeoutMS), r.RemoteAddr)

		if p.AgentID == 0 {
			// 内置扫描
			tid := tid
			cidr := cidr
			s.agentHub.TrackDiscoverTask(tid, cidr)
			go func() {
				cfg := discovery.DefaultDiscoverConfig()
				cfg.TaskID = tid
				cfg.CIDR = cidr
				cfg.Timeout = time.Duration(p.TimeoutMS) * time.Millisecond
				if p.Community != "" {
					cfg.Community = p.Community
				}
				if p.Port > 0 {
					cfg.Port = p.Port
				}
				cfg.ProgressFn = func(scanned, total, found int, devices []discovery.DiscoveredDevice) {
					var devs []proto.DiscoveredDevice
					for _, d := range devices {
						devs = append(devs, proto.DiscoveredDevice{
							IP: d.IP, SysName: d.SysName, SysDescr: d.SysDescr, SysObjectID: d.SysObjectID,
						})
					}
					s.agentHub.UpdateDiscoverProgress(tid, scanned, total, found, devs)
				}
				// context.Background()：任务不随 HTTP 请求结束而取消，
				// 整体兜底超时 = 单 IP 超时 × 总数（bounded by MaxAge anyway）。
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
				defer cancel()
				devices, derr := discovery.Discover(ctx, cfg)
				if derr != nil {
					// 失败伪装"发现 0 台"会误导排查，必须留痕（任务仍标记完成，错误经日志可见）。
					s.logger.Warn("server: local discovery scan failed", "cidr", cidr, "err", derr)
				}
				var out []proto.DiscoveredDevice
				for _, d := range devices {
					out = append(out, proto.DiscoveredDevice{
						IP: d.IP, SysName: d.SysName, SysDescr: d.SysDescr, SysObjectID: d.SysObjectID,
					})
				}
				s.agentHub.CompleteDiscoverTask(tid, &proto.DiscoverResponse{TaskID: tid, Devices: out})
				// 发现设备非空 → discovery 事件（自动发现动作通知）。
				// 远程 agent 路径由 discoverHookHub（CompleteDiscoverTask 包装）触发。
				if len(out) > 0 {
					s.notifyDiscovery(context.Background(), cidr, 0, out)
				}
			}()
		} else {
			// 远程 agent（StartDiscoverViaAgent 内部注册任务跟踪）
			if err := s.agentHub.StartDiscoverViaAgent(context.Background(), p.AgentID, proto.DiscoverRequest{
				TaskID: tid, CIDR: cidr, Community: p.Community, Port: p.Port, TimeoutMS: p.TimeoutMS,
			}); err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"task_ids": taskIDs, "count": len(taskIDs)})
}

// handleDiscoverProgress 查询单个发现任务的进度与结果。
func (s *Server) handleDiscoverProgress(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "taskID")
	if taskID == "" {
		taskID = r.URL.Query().Get("task_id")
	}
	task := s.agentHub.GetDiscoverProgress(taskID)
	if task == nil {
		writeError(w, http.StatusNotFound, "task not found or expired")
		return
	}
	resp := map[string]any{
		"task_id":  task.TaskID,
		"target":   task.Target,
		"agent_id": task.AgentID,
		"scanned":  task.Scanned,
		"total":    task.Total,
		"found":    task.Found,
		"done":     task.Done,
		"start_at": task.StartAt,
		"devices":  []proto.DiscoveredDevice{},
	}
	if task.Result != nil && len(task.Result.Devices) > 0 {
		resp["devices"] = task.Result.Devices
	} else if len(task.Devices) > 0 {
		resp["devices"] = task.Devices
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleCancelDiscover 取消发现任务（尽力而为：标记 done，agent 无法中断 UDP 探测）。
func (s *Server) handleCancelDiscover(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "taskID")
	s.agentHub.CancelDiscoverTask(taskID)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleDeleteDiscover 删除单个发现任务（前端主动清理已完成/无用的任务）。
func (s *Server) handleDeleteDiscover(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "taskID")
	s.agentHub.DeleteDiscoverTask(taskID)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleClearDiscover 清空全部已完成发现任务（保留进行中的）。
func (s *Server) handleClearDiscover(w http.ResponseWriter, r *http.Request) {
	s.agentHub.DeleteAllDiscoverTasks()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func newDiscoverTaskID() string {
	raw := make([]byte, 8)
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
}

// parseTargets 将多目标输入解析为 CIDR 列表。
// 支持逗号或换行分隔，每项可以是 CIDR、IP 段（192.168.1.1-50）、单 IP。
func parseTargets(input string) []string {
	var out []string
	for _, line := range strings.Split(input, ",") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		cidr := normalizeTarget(line)
		if cidr != "" {
			out = append(out, cidr)
		}
	}
	return out
}

// normalizeTarget 将单个输入规范化为 CIDR。
func normalizeTarget(input string) string {
	input = strings.TrimSpace(input)
	if input == "" {
		return ""
	}
	if strings.Contains(input, "/") {
		return input
	}
	if strings.Contains(input, "-") {
		parts := strings.SplitN(input, "-", 2)
		base := parts[0]
		octets := strings.Split(base, ".")
		if len(octets) >= 3 {
			return octets[0] + "." + octets[1] + "." + octets[2] + ".0/24"
		}
		return ""
	}
	parts := strings.Split(input, ".")
	if len(parts) == 4 {
		return input + "/32"
	}
	return ""
}

func agentLabel(id int64) string {
	if id == 0 {
		return "hub builtin"
	}
	return fmt.Sprintf("agent #%d", id)
}

// handleListDiscoverTasks 列出全部发现任务（活跃+已完成未清理），
// 前端刷新页面后调用以恢复任务列表。
func (s *Server) handleListDiscoverTasks(w http.ResponseWriter, r *http.Request) {
	tasks := s.agentHub.ListDiscoverTasks()
	out := make([]map[string]any, 0, len(tasks))
	for _, t := range tasks {
		devices := []proto.DiscoveredDevice{}
		if t.Result != nil && len(t.Result.Devices) > 0 {
			devices = t.Result.Devices
		} else if len(t.Devices) > 0 {
			devices = t.Devices
		}
		out = append(out, map[string]any{
			"task_id":  t.TaskID,
			"agent_id": t.AgentID,
			"target":   t.Target,
			"scanned":  t.Scanned,
			"total":    t.Total,
			"found":    t.Found,
			"done":     t.Done,
			"start_at": t.StartAt,
			"devices":  devices,
		})
	}
	writeJSON(w, http.StatusOK, out)
}
