package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"go-mon/internal/alerting"
	"go-mon/internal/domain"
	"go-mon/internal/storage"
	"go-mon/internal/template"
)

// templatePayload 是创建/更新模板的请求体。
type templatePayload struct {
	Name string `json:"name"` // 仅创建时使用
	Yaml string `json:"yaml"`
}

// handleGetTemplate 返回单个模板。
func (s *Server) handleGetTemplate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid template id")
		return
	}
	tpl, err := s.store.GetTemplate(r.Context(), id)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "template not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load template failed")
		return
	}
	writeJSON(w, http.StatusOK, tpl)
}

// handleCreateTemplate 创建自定义模板（保存前做完整校验）。
func (s *Server) handleCreateTemplate(w http.ResponseWriter, r *http.Request) {
	var p templatePayload
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if p.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	f, err := template.Validate(p.Yaml)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if f.Template == "" {
		writeError(w, http.StatusBadRequest, "yaml must declare the 'template' field")
		return
	}
	id, err := s.store.CreateTemplate(r.Context(), p.Name, p.Yaml)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "create template failed")
		return
	}
	s.syncTemplateTriggers(r.Context(), domain.Template{ID: id, Name: p.Name, Yaml: p.Yaml})
	s.agentCtl.Reload()
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

// handleUpdateTemplate 更新模板 YAML（内置模板同样可编辑：更新即置
// user_modified，启动同步不再用发布物覆盖，见 storage.UpdateTemplate）。
func (s *Server) handleUpdateTemplate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid template id")
		return
	}
	var p templatePayload
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if _, err := template.Validate(p.Yaml); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	err = s.store.UpdateTemplate(r.Context(), id, p.Yaml)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, "template not found")
	case err != nil:
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		s.syncTemplateTriggers(r.Context(), domain.Template{ID: id, Yaml: p.Yaml})
		s.agentCtl.Reload()
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

// handleDeleteTemplate 删除模板；仍被设备挂载的模板返回 409。内置模板同样
// 可删除（对齐 Zabbix），删除时登记墓碑防止启动 seed 复活。
func (s *Server) handleDeleteTemplate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid template id")
		return
	}
	err = s.store.DeleteTemplate(r.Context(), id)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, "template not found")
	case err != nil:
		status := http.StatusBadRequest
		var inUse *storage.TemplateInUseError
		if errors.As(err, &inUse) {
			status = http.StatusConflict
		}
		writeError(w, status, err.Error())
	default:
		// 随模板删除联动清理其同步触发器（对齐 Zabbix：删除模板连带删除触发器）。
		if err := s.store.DeleteTemplateTriggerRules(r.Context(), id); err != nil {
			s.logger.Warn("templates: delete template trigger rules failed", "template", id, "err", err)
		}
		s.agentCtl.Reload()
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

// handleCopyTemplate 复制模板为新模板（复制 YAML 内容，去除 builtin 标记）。

// yamlTemplateName 从模板 YAML 文本提取 template 字段值。
func yamlTemplateName(yamlText string) string {
	for _, line := range strings.Split(yamlText, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "template:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "template:"))
		}
	}
	return ""
}

func (s *Server) handleCopyTemplate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid template id")
		return
	}
	tpl, err := s.store.GetTemplate(r.Context(), id)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "template not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load template failed")
		return
	}
	var p struct {
		Name string `json:"name"` // 新模板的记录名
	}
	if err := jsonDecode(r, &p); err != nil || p.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required for the copy")
		return
	}
	// 修改 YAML 的 template 字段为唯一值。
	yamlCopy := strings.Replace(tpl.Yaml, "template: "+yamlTemplateName(tpl.Yaml), "template: "+p.Name, 1)
	newID, err := s.store.CreateTemplate(r.Context(), p.Name, yamlCopy)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "copy template failed")
		return
	}
	s.syncTemplateTriggers(r.Context(), domain.Template{ID: newID, Name: p.Name, Yaml: yamlCopy})
	s.agentCtl.Reload()
	writeJSON(w, http.StatusCreated, map[string]int64{"id": newID})
}

// syncTemplateTriggers 将模板 YAML 的 triggers 段同步为告警规则（对齐 Zabbix：
// 触发器定义在模板上，保存模板即生效）。失败仅记录日志不阻断保存流程——
// 触发器同步可由再次保存模板修复，不应阻塞采集配置变更。
func (s *Server) syncTemplateTriggers(ctx context.Context, tpl domain.Template) {
	rules, err := template.TriggerRules(tpl.Yaml)
	if err != nil {
		return // YAML 已在保存前校验过，此处防御性地忽略
	}
	if err := s.store.SyncTemplateTriggers(ctx, tpl.ID, tpl.Name, rules); err != nil {
		s.logger.Error("templates: sync template triggers failed", "template", tpl.ID, "err", err)
	}
}

// handleValidateTemplateTrigger 触发器验证（dry-run）：对模板触发器表达式做一次
// 纯计算并返回每个"设备×实例"的计算过程（引用取值、代入表达式、结果），不发通知不写状态。
// body: { expr, recovery_expr?, device_id? }
func (s *Server) handleValidateTemplateTrigger(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid template id")
		return
	}
	var p struct {
		Expr         string `json:"expr"`
		RecoveryExpr string `json:"recovery_expr"`
		DeviceID     int64  `json:"device_id"`
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if _, err := s.store.GetTemplate(r.Context(), id); err != nil {
		writeError(w, http.StatusNotFound, "template not found")
		return
	}
	rows, err := s.TriggerValidate.DebugEvaluateExpr(r.Context(), p.Expr, p.RecoveryExpr, p.DeviceID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if rows == nil {
		rows = []alerting.TriggerDebugRow{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"rows": rows})
}

// handleTemplateTriggerInputs 验证流程取值步：解析表达式引用，返回
// { devices(绑定本模板的设备), refs(引用指标), instances(各实例最新原始值) }。
// 供前端「选择设备 → 选择接口 → 获取值」的逐步式选择，device_id=0 时返回全部设备实例。
func (s *Server) handleTemplateTriggerInputs(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid template id")
		return
	}
	var p struct {
		Expr     string `json:"expr"`
		DeviceID int64  `json:"device_id"`
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if _, err := s.store.GetTemplate(r.Context(), id); err != nil {
		writeError(w, http.StatusNotFound, "template not found")
		return
	}
	// 绑定本模板的设备（对齐触发器求值范围：验证面向的就是这些设备）
	type devItem struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
		IP   string `json:"ip"`
	}
	devices, err := s.store.ListDevices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list devices failed")
		return
	}
	bound := []devItem{}
	for _, d := range devices {
		for _, tid := range d.TemplateIDs {
			if tid == id {
				bound = append(bound, devItem{ID: d.ID, Name: d.Name, IP: d.Host})
				break
			}
		}
	}
	refs, rows, err := s.TriggerValidate.TriggerInputs(r.Context(), p.Expr, p.DeviceID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// 对齐求值范围：device_id=0 时 TriggerInputs 返回全部设备实例，这里过滤掉未绑定本模板的，
	// 保证验证弹窗展示的实例与触发器实际评估的设备一致。
	if p.DeviceID == 0 && len(bound) > 0 {
		boundSet := map[int64]bool{}
		for _, d := range bound {
			boundSet[d.ID] = true
		}
		filtered := []alerting.TriggerInputRow{}
		for _, row := range rows {
			if boundSet[row.DeviceID] {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
	}
	if refs == nil {
		refs = []alerting.TriggerInputRef{}
	}
	if rows == nil {
		rows = []alerting.TriggerInputRow{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": bound, "refs": refs, "instances": rows})
}
