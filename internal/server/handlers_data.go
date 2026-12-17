package server

// handlers_data.go：配置数据导入导出。
// 覆盖设备清单（含凭据明文，导出文件须妥善保管）、模板、全局宏、命名正则。
// 导入按名称 upsert：同名覆盖、不存在创建；跨环境 ID 引用（设备挂载的模板）
// 以名称为桥接导出/还原；卡片模板与 agent 归属不导入（属环境本地数据）。

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"go-mon/internal/domain"
	"go-mon/internal/storage"
)

// exportPayload 是导出文件的顶层结构。
type exportPayload struct {
	Version    int               `json:"version"` // 2：新增 transforms（旧 v1 文件仍可正常导入）
	ExportedAt time.Time         `json:"exported_at"`
	Devices    []exportDevice    `json:"devices"`
	Templates  []exportTemplate  `json:"templates"`
	Macros     []exportMacro     `json:"macros"`
	Regexes    []exportRegex     `json:"regexes"`
	Transforms []exportTransform `json:"transforms"`
}

type exportDevice struct {
	Name          string            `json:"name"`
	Host          string            `json:"host"`
	Port          int               `json:"port"`
	Auth          domain.SNMPAuth   `json:"auth"`
	Macros        map[string]string `json:"macros,omitempty"`
	TemplateNames []string          `json:"template_names"` // 挂载模板按名导出（ID 跨环境不可复用）
}

type exportTemplate struct {
	Name string `json:"name"`
	Yaml string `json:"yaml"`
}

type exportMacro struct {
	Name        string `json:"name"`
	Value       string `json:"value"`
	Description string `json:"description"`
}

type exportRegex struct {
	Name        string                `json:"name"`
	Description string                `json:"description"`
	Subs        []domain.RegexSubExpr `json:"expressions"`
}

type exportTransform struct {
	Name        string            `json:"name"`
	Kind        string            `json:"kind"`
	Description string            `json:"description"`
	Params      map[string]string `json:"params,omitempty"`
}

// exportSelection 是导出请求体的名称选择集；字段缺省/空数组 = 该类全选（body 为空 = 全导出）。
type exportSelection struct {
	Devices    []string `json:"devices,omitempty"`
	Templates  []string `json:"templates,omitempty"`
	Macros     []string `json:"macros,omitempty"`
	Regexes    []string `json:"regexes,omitempty"`
	Transforms []string `json:"transforms,omitempty"`
}

// toSet 把名单转集合；pick 判断名称是否在集合内（空集合 = 全选）。
func toSet(names []string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}
	return set
}

func pick(set map[string]bool, name string) bool {
	return len(set) == 0 || set[name]
}

// handleExportData 按请求体的选择集组装配置数据为 JSON 文件下载。
// 请求体为空 = 全量导出；body 非法 JSON 返回 400。
func (s *Server) handleExportData(w http.ResponseWriter, r *http.Request) {
	var sel exportSelection
	if err := json.NewDecoder(r.Body).Decode(&sel); err != nil && err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid selection")
		return
	}
	selDevices, selTemplates, selMacros := toSet(sel.Devices), toSet(sel.Templates), toSet(sel.Macros)
	selRegexes, selTransforms := toSet(sel.Regexes), toSet(sel.Transforms)

	devices, err := s.store.ListDevices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "export devices failed")
		return
	}
	templates, err := s.store.ListTemplates(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "export templates failed")
		return
	}
	macros, err := s.store.ListGlobalMacros(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "export macros failed")
		return
	}
	regexes, err := s.store.ListGlobalRegexes(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "export regexes failed")
		return
	}
	transforms, err := s.store.ListGlobalTransforms(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "export transforms failed")
		return
	}

	// 模板 ID → 名称映射（设备的 TemplateIDs 转名导出）
	tname := map[int64]string{}
	for _, t := range templates {
		tname[t.ID] = t.Name
	}
	out := exportPayload{Version: 2, ExportedAt: time.Now()}
	for _, d := range devices {
		if !pick(selDevices, d.Name) {
			continue
		}
		ed := exportDevice{Name: d.Name, Host: d.Host, Port: d.Port, Auth: d.Auth, Macros: d.Macros}
		for _, id := range d.TemplateIDs {
			if n := tname[id]; n != "" {
				ed.TemplateNames = append(ed.TemplateNames, n)
			}
		}
		if ed.TemplateNames == nil {
			ed.TemplateNames = []string{}
		}
		out.Devices = append(out.Devices, ed)
	}
	if out.Devices == nil {
		out.Devices = []exportDevice{}
	}
	for _, t := range templates {
		if !pick(selTemplates, t.Name) {
			continue
		}
		out.Templates = append(out.Templates, exportTemplate{Name: t.Name, Yaml: t.Yaml})
	}
	if out.Templates == nil {
		out.Templates = []exportTemplate{}
	}
	for _, m := range macros {
		if m.Builtin {
			continue // 内置宏由程序自带，导入导出只关注用户数据
		}
		if !pick(selMacros, m.Name) {
			continue
		}
		out.Macros = append(out.Macros, exportMacro{Name: m.Name, Value: m.Value, Description: m.Description})
	}
	if out.Macros == nil {
		out.Macros = []exportMacro{}
	}
	for _, re := range regexes {
		if re.Builtin {
			continue
		}
		if !pick(selRegexes, re.Name) {
			continue
		}
		er := exportRegex{Name: re.Name, Description: re.Description}
		for _, sub := range re.Subs {
			er.Subs = append(er.Subs, domain.RegexSubExpr{
				Position: sub.Position, Type: sub.Type, Expression: sub.Expression,
				CaseSensitive: sub.CaseSensitive, Delimiter: sub.Delimiter,
			})
		}
		if er.Subs == nil {
			er.Subs = []domain.RegexSubExpr{}
		}
		out.Regexes = append(out.Regexes, er)
	}
	if out.Regexes == nil {
		out.Regexes = []exportRegex{}
	}
	// 预处理模板：内置项不存库（ListGlobalTransforms 天然只含用户自定义），按名过滤即可。
	for _, t := range transforms {
		if !pick(selTransforms, t.Name) {
			continue
		}
		out.Transforms = append(out.Transforms, exportTransform{Name: t.Name, Kind: t.Kind, Description: t.Description, Params: t.Params})
	}
	if out.Transforms == nil {
		out.Transforms = []exportTransform{}
	}

	w.Header().Set("Content-Disposition", `attachment; filename="go-mon-export-`+time.Now().Format("20060102-150405")+`.json"`)
	writeJSON(w, http.StatusOK, out)
}

// importPayload 与 exportPayload 同构；导入按名称 upsert。
type importPayload exportPayload

// importResult 是导入结果摘要（每类条目的创建/更新计数与错误清单）。
type importResult struct {
	TemplatesCreated  int      `json:"templates_created"`
	TemplatesUpdated  int      `json:"templates_updated"`
	DevicesCreated    int      `json:"devices_created"`
	DevicesUpdated    int      `json:"devices_updated"`
	MacrosUpserted    int      `json:"macros_upserted"`
	RegexesUpserted   int      `json:"regexes_upserted"`
	TransformsUpserted int     `json:"transforms_upserted"`
	Errors            []string `json:"errors,omitempty"`
}

// handleImportData 解析导出文件并按名称 upsert 全部数据。
func (s *Server) handleImportData(w http.ResponseWriter, r *http.Request) {
	var p importPayload
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid payload")
		return
	}
	res := importResult{Errors: []string{}}
	ctx := r.Context()

	// 1) 模板：同名更新（含内置标记的行跳过——内置模板由程序 embed 管理），否则创建。
	tbyName := map[string]int64{}
	existing, err := s.store.ListTemplates(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "import: list templates failed")
		return
	}
	for _, t := range existing {
		tbyName[t.Name] = t.ID
	}
	for _, t := range p.Templates {
		name := strings.TrimSpace(t.Name)
		if name == "" || strings.TrimSpace(t.Yaml) == "" {
			continue
		}
		if id, ok := tbyName[name]; ok {
			if err := s.store.UpdateTemplate(ctx, id, t.Yaml); err != nil {
				res.Errors = append(res.Errors, "template "+name+": "+err.Error())
				continue
			}
			res.TemplatesUpdated++
		} else {
			if _, err := s.store.CreateTemplate(ctx, name, t.Yaml); err != nil {
				res.Errors = append(res.Errors, "template "+name+": "+err.Error())
				continue
			}
			res.TemplatesCreated++
		}
	}
	// 重新加载模板：为设备挂载建立 名称→ID 映射（含刚导入的）
	templates, err := s.store.ListTemplates(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "import: reload templates failed")
		return
	}
	tid := map[string]int64{}
	for _, t := range templates {
		tid[t.Name] = t.ID
	}

	// 2) 宏与正则：按名 upsert（宏值/正则子表达式整体覆盖）；
	//    内置名单跳过——防御手编文件以同名用户值覆盖内置数据。
	existingMacros, err := s.store.ListGlobalMacros(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "import: list macros failed")
		return
	}
	mBuiltin := map[string]bool{}
	for _, m := range existingMacros {
		if m.Builtin {
			mBuiltin[m.Name] = true
		}
	}
	// 虚拟内置宏 {$SYS_NAME} 不存库（列表接口注入），storage 层看不到，需显式加入防御名单
	mBuiltin[builtinMacroSysName] = true
	for _, m := range p.Macros {
		if m.Name == "" {
			continue
		}
		if mBuiltin[m.Name] {
			res.Errors = append(res.Errors, "macro "+m.Name+": builtin, skipped")
			continue
		}
		if err := s.store.UpsertGlobalMacro(ctx, m.Name, m.Value, m.Description); err != nil {
			res.Errors = append(res.Errors, "macro "+m.Name+": "+err.Error())
			continue
		}
		res.MacrosUpserted++
	}
	existingRegexes, err := s.store.ListGlobalRegexes(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "import: list regexes failed")
		return
	}
	rBuiltin := map[string]bool{}
	for _, re := range existingRegexes {
		if re.Builtin {
			rBuiltin[re.Name] = true
		}
	}
	for _, re := range p.Regexes {
		if re.Name == "" {
			continue
		}
		if rBuiltin[re.Name] {
			res.Errors = append(res.Errors, "regex "+re.Name+": builtin, skipped")
			continue
		}
		if err := s.store.UpsertGlobalRegex(ctx, re.Name, re.Description, re.Subs); err != nil {
			res.Errors = append(res.Errors, "regex "+re.Name+": "+err.Error())
			continue
		}
		res.RegexesUpserted++
	}
	// 预处理模板：按名 upsert；命中内置名单（domain.BuiltinTransforms）的跳过——
	// 防御手编文件以同名用户项覆盖内置模板的解析行为。
	for _, t := range p.Transforms {
		name := strings.TrimSpace(t.Name)
		if name == "" {
			continue
		}
		builtin := false
		for _, bt := range domain.BuiltinTransforms {
			if bt.Name == name {
				builtin = true
				break
			}
		}
		if builtin {
			res.Errors = append(res.Errors, "transform "+name+": builtin, skipped")
			continue
		}
		if err := s.store.UpsertGlobalTransform(ctx, name, t.Kind, t.Description, t.Params); err != nil {
			res.Errors = append(res.Errors, "transform "+name+": "+err.Error())
			continue
		}
		res.TransformsUpserted++
	}

	// 3) 设备：同名更新，否则创建；模板挂载按名解析，缺模板记警告不阻断。
	devbyName := map[string]domain.Device{}
	devices, err := s.store.ListDevices(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "import: list devices failed")
		return
	}
	for _, d := range devices {
		devbyName[d.Name] = d
	}
	for _, ed := range p.Devices {
		name := strings.TrimSpace(ed.Name)
		host := strings.TrimSpace(ed.Host)
		if name == "" || host == "" {
			continue
		}
		// 导入设备默认开启卡片自动尺寸（对齐编辑表单新建默认）。
		in := storage.DeviceInput{Name: name, Host: host, Port: ed.Port, Auth: ed.Auth, Macros: ed.Macros, CardAutoSize: true}
		for _, tn := range ed.TemplateNames {
			if id, ok := tid[tn]; ok {
				in.TemplateIDs = append(in.TemplateIDs, id)
			} else {
				res.Errors = append(res.Errors, "device "+name+": template "+tn+" not found, skipped mount")
			}
		}
		if in.TemplateIDs == nil {
			in.TemplateIDs = []int64{}
		}
		if prev, ok := devbyName[name]; ok {
			in.AgentID, in.GroupID, in.CardTemplateID = prev.AgentID, prev.GroupID, prev.CardTemplateID
			if err := s.store.UpdateDevice(ctx, prev.ID, in); err != nil {
				res.Errors = append(res.Errors, "device "+name+": "+err.Error())
				continue
			}
			res.DevicesUpdated++
		} else {
			if _, err := s.store.CreateDevice(ctx, in); err != nil {
				res.Errors = append(res.Errors, "device "+name+": "+err.Error())
				continue
			}
			res.DevicesCreated++
		}
	}

	writeJSON(w, http.StatusOK, res)
}
