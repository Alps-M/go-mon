package server

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"go-mon/internal/domain"
	"go-mon/internal/storage"
)

// 全局宏与命名正则的名称约束（Zabbix 风格）：
// 宏名大写字母/数字/下划线/点；正则名小写字母/数字/下划线。
var (
	macroNameRe = regexp.MustCompile(`^[A-Z][A-Z0-9_.]*$`)
	regexNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// builtinMacroSysName 是虚拟内置宏 {$SYS_NAME} 的名称（不存库，列表接口注入）。
// 导入防御需同步跳过该名称，防止手编文件以同名用户值写库造成重复。
const builtinMacroSysName = "{$SYS_NAME}"

// handleListGlobalMacros 返回全部全局宏。
// 追加只读的内置宏 {$SYS_NAME}（设备名称模板专用：展开为设备 sysName，
// 由采集批次自动改名消费，不在数据库中存储，故以虚拟条目形式注入列表）。
func (s *Server) handleListGlobalMacros(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListGlobalMacros(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list macros failed")
		return
	}
	if items == nil {
		items = []storage.GlobalMacro{}
	}
	items = append(items, storage.GlobalMacro{
		Name:        builtinMacroSysName,
		Value:       "<sysName>",
		Description: "内置宏：展开为设备 SNMP sysName。用于设备名称模板（如 {$SYS_NAME}、{$SYS_NAME}-核心），设备可达后自动命名；也可在添加设备时留空名称自动启用。",
		Builtin:     true,
	})
	writeJSON(w, http.StatusOK, items)
}

// handleUpsertGlobalMacro 创建/更新全局宏。
func (s *Server) handleUpsertGlobalMacro(w http.ResponseWriter, r *http.Request) {
	var p struct {
		Name        string `json:"name"`
		Value       string `json:"value"`
		Description string `json:"description"`
	}
	if err := jsonDecode(r, &p); err != nil || p.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if !macroNameRe.MatchString(p.Name) {
		writeError(w, http.StatusBadRequest, "macro name must match [A-Z][A-Z0-9_.]* (如 SNMP_COMMUNITY)")
		return
	}
	if err := s.store.UpsertGlobalMacro(r.Context(), p.Name, p.Value, p.Description); err != nil {
		writeError(w, http.StatusInternalServerError, "upsert failed")
		return
	}
	s.store.LogOperation(r.Context(), s.currentUsername(r), "upsert", "global_macro", p.Name, "updated global macro {"+"$"+p.Name+"}", r.RemoteAddr)
	s.reloadOnGlobalVarsChange()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleDeleteGlobalMacro 删除全局宏。
func (s *Server) handleDeleteGlobalMacro(w http.ResponseWriter, r *http.Request) {
	name := chiURLParam(r, "name")
	if err := s.store.DeleteGlobalMacro(r.Context(), name); err != nil {
		if err == storage.ErrNotFound {
			writeError(w, http.StatusNotFound, "macro not found")
			return
		}
		// 内置项删除保护
		if strings.Contains(err.Error(), "builtin") {
			writeError(w, http.StatusConflict, "内置宏不可删除（内置项随重新部署自动恢复，可编辑值）")
			return
		}
		writeError(w, http.StatusInternalServerError, "delete failed")
		return
	}
	s.store.LogOperation(r.Context(), s.currentUsername(r), "delete", "global_macro", name, "deleted global macro", r.RemoteAddr)
	s.reloadOnGlobalVarsChange()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleListGlobalRegexes 返回全部全局正则。
func (s *Server) handleListGlobalRegexes(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListGlobalRegexes(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list regexes failed")
		return
	}
	if items == nil {
		items = []storage.GlobalRegex{}
	}
	writeJSON(w, http.StatusOK, items)
}

// handleUpsertGlobalRegex 创建/更新全局正则（Zabbix 风格：名称 + 子表达式列表）。
func (s *Server) handleUpsertGlobalRegex(w http.ResponseWriter, r *http.Request) {
	var p struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Expressions []struct {
			Type          string `json:"type"`
			Expression    string `json:"expression"`
			CaseSensitive bool   `json:"case_sensitive"`
			Delimiter     string `json:"delimiter"`
		} `json:"expressions"`
	}
	if err := jsonDecode(r, &p); err != nil || p.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if !regexNameRe.MatchString(p.Name) {
		writeError(w, http.StatusBadRequest, "regex name must match [a-z][a-z0-9_]* (如 nullif)")
		return
	}
	if len(p.Expressions) == 0 {
		writeError(w, http.StatusBadRequest, "at least one expression is required")
		return
	}
	validTypes := map[string]bool{
		domain.RegexTypeIncluded: true, domain.RegexTypeAnyIncluded: true,
		domain.RegexTypeNotIncluded: true, domain.RegexTypeTrue: true, domain.RegexTypeFalse: true,
	}
	subs := make([]domain.RegexSubExpr, 0, len(p.Expressions))
	for i, e := range p.Expressions {
		if !validTypes[e.Type] {
			writeError(w, http.StatusBadRequest, "expression "+strconv.Itoa(i+1)+": unknown type")
			return
		}
		if e.Expression == "" {
			writeError(w, http.StatusBadRequest, "expression "+strconv.Itoa(i+1)+": expression is required")
			return
		}
		// 正则类子表达式保存前编译校验
		if e.Type == domain.RegexTypeTrue || e.Type == domain.RegexTypeFalse {
			if _, err := regexp.Compile(e.Expression); err != nil {
				writeError(w, http.StatusBadRequest, "expression "+strconv.Itoa(i+1)+": invalid regex: "+err.Error())
				return
			}
		}
		subs = append(subs, domain.RegexSubExpr{
			Position: i, Type: e.Type, Expression: e.Expression,
			CaseSensitive: e.CaseSensitive, Delimiter: e.Delimiter,
		})
	}
	if err := s.store.UpsertGlobalRegex(r.Context(), p.Name, p.Description, subs); err != nil {
		writeError(w, http.StatusInternalServerError, "upsert failed")
		return
	}
	s.store.LogOperation(r.Context(), s.currentUsername(r), "upsert", "global_regex", p.Name,
		"updated global regex @"+p.Name+" ("+strconv.Itoa(len(subs))+" expressions)", r.RemoteAddr)
	s.reloadOnGlobalVarsChange()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleDeleteGlobalRegex 删除全局正则。
func (s *Server) handleDeleteGlobalRegex(w http.ResponseWriter, r *http.Request) {
	name := chiURLParam(r, "name")
	if err := s.store.DeleteGlobalRegex(r.Context(), name); err != nil {
		if err == storage.ErrNotFound {
			writeError(w, http.StatusNotFound, "regex not found")
			return
		}
		if strings.Contains(err.Error(), "builtin") {
			writeError(w, http.StatusConflict, "内置正则不可删除（内置项随重新部署自动恢复，可编辑子表达式）")
			return
		}
		writeError(w, http.StatusInternalServerError, "delete failed")
		return
	}
	s.store.LogOperation(r.Context(), s.currentUsername(r), "delete", "global_regex", name, "deleted global regex", r.RemoteAddr)
	s.reloadOnGlobalVarsChange()
}

// transformNameRe 预处理模板引用名规则：小写开头 + 小写字母/数字/下划线/连字符
//（与内置模板 mac 命名风格一致；YAML/JSON 序列化安全）。
var transformNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// handleListGlobalTransforms 返回全部全局预处理模板。
func (s *Server) handleListGlobalTransforms(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListGlobalTransforms(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list transforms failed")
		return
	}
	if items == nil {
		items = []storage.GlobalTransform{}
	}
	writeJSON(w, http.StatusOK, items)
}

// handleUpsertGlobalTransform 创建/更新全局预处理模板。
// kind 必须是已知转换种类（当前 mac），防止存入永远不生效的未知类型。
func (s *Server) handleUpsertGlobalTransform(w http.ResponseWriter, r *http.Request) {
	var p struct {
		Name        string            `json:"name"`
		Kind        string            `json:"kind"`
		Description string            `json:"description"`
		Params      map[string]string `json:"params"`
	}
	if err := jsonDecode(r, &p); err != nil || p.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if !transformNameRe.MatchString(p.Name) {
		writeError(w, http.StatusBadRequest, "transform name must match [a-z][a-z0-9_-]* (如 strip_unit)")
		return
	}
	// kind/params 统一走 domain 校验（与模板级 transforms 同规则）：
	// 未知种类、replace/extract 缺 pattern 或 pattern 非法均在保存时拒绝
	if err := domain.ValidateTransformDef("transform "+p.Name, domain.TransformDef{Name: p.Name, Kind: p.Kind, Params: p.Params}); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.UpsertGlobalTransform(r.Context(), p.Name, p.Kind, p.Description, p.Params); err != nil {
		writeError(w, http.StatusInternalServerError, "upsert failed")
		return
	}
	s.store.LogOperation(r.Context(), s.currentUsername(r), "upsert", "global_transform", p.Name,
		"updated global transform "+p.Name+" ("+p.Kind+")", r.RemoteAddr)
	s.reloadOnGlobalVarsChange()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleDeleteGlobalTransform 删除全局预处理模板。
// 仍被模板发现列引用的项由计划编译校验拦截（重编译报 unknown transform，
// 单设备配置问题不阻断其余设备），此处不再做引用检查。
func (s *Server) handleDeleteGlobalTransform(w http.ResponseWriter, r *http.Request) {
	name := chiURLParam(r, "name")
	if err := s.store.DeleteGlobalTransform(r.Context(), name); err != nil {
		if err == storage.ErrNotFound {
			writeError(w, http.StatusNotFound, "transform not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "delete failed")
		return
	}
	s.store.LogOperation(r.Context(), s.currentUsername(r), "delete", "global_transform", name, "deleted global transform", r.RemoteAddr)
	s.reloadOnGlobalVarsChange()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// reloadOnGlobalVarsChange 宏/正则变更后重编译采集计划
// （宏可能参与认证字段展开与 LLD 过滤，必须重新下发到 agent）。
func (s *Server) reloadOnGlobalVarsChange() {
	s.agentCtl.Reload()
}
