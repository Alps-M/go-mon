package server

// handlers_templates_share.go：模板分享包导出/导入（整改 F-15）。
// 与通用 /api/export|import 的差异：仅承载模板（templates 能力域权限）、
// 按 ids 选择导出、导入冲突默认跳过（overwrite=true 才覆盖既有模板）——
// 适合把自定义模板分享给他人且不会误覆盖对方同名定制。
// 包内只含 name+yaml：builtin/user_modified 等部署本地元数据不导出
// （builtin 身份由目标环境启动 seed 管理，导入方一律落为自定义模板）。

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"go-mon/internal/domain"
	"go-mon/internal/template"
)

// templateBundleItem 是分享包中的单个模板（只含内容，不含部署本地元数据）。
type templateBundleItem struct {
	Name string `json:"name" yaml:"name"`
	Yaml string `json:"yaml" yaml:"yaml"`
}

// templateBundle 是分享包顶层结构。
// 容器格式支持 JSON 与 YAML：JSON 是 YAML 子集，导入端统一用 yaml.Unmarshal 解析，
// 两种格式（含旧版导出的 JSON 包）均可导入；导出格式由 format 参数选择。
type templateBundle struct {
	Kind       string               `json:"kind" yaml:"kind"` // go-mon-template-bundle
	Version    int                  `json:"version" yaml:"version"`
	ExportedAt time.Time            `json:"exported_at" yaml:"exported_at"`
	Templates  []templateBundleItem `json:"templates" yaml:"templates"`
}

// templateImportResult 是导入结果摘要。
type templateImportResult struct {
	Created int      `json:"created"`
	Updated int      `json:"updated"`
	Skipped int      `json:"skipped"`
	Errors  []string `json:"errors,omitempty"`
}

// parseTemplateIDs 解析 ids 查询参数（逗号分隔模板 ID）；空参数返回空切片。
func parseTemplateIDs(raw string) ([]int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var out []int64
	for _, s := range strings.Split(raw, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("invalid template id %q", s)
		}
		out = append(out, id)
	}
	return out, nil
}

// resolveImportAction 依据既有名称集合与 overwrite 决定单条导入动作：
// "" 跳过（同名且未允许覆盖）、"create" 新建、"update" 覆盖更新。
func resolveImportAction(name string, existing map[string]int64, overwrite bool) string {
	if _, ok := existing[name]; !ok {
		return "create"
	}
	if overwrite {
		return "update"
	}
	return ""
}

// handleExportTemplates 组装模板分享包文件下载。
// ?ids=1,2,3 指定导出集合（缺省 = 全部模板）；
// ?format=yaml 输出 YAML 容器（缺省 JSON，兼容旧版导入端）。
func (s *Server) handleExportTemplates(w http.ResponseWriter, r *http.Request) {
	ids, err := parseTemplateIDs(r.URL.Query().Get("ids"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var tpls []domain.Template
	if len(ids) == 0 {
		tpls, err = s.store.ListTemplates(r.Context())
	} else {
		tpls, err = s.store.GetTemplatesByIDs(r.Context(), ids)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "export templates failed")
		return
	}
	out := templateBundle{Kind: "go-mon-template-bundle", Version: 1, ExportedAt: time.Now()}
	for _, t := range tpls {
		out.Templates = append(out.Templates, templateBundleItem{Name: t.Name, Yaml: t.Yaml})
	}
	if out.Templates == nil {
		out.Templates = []templateBundleItem{}
	}
	// 容器格式：默认 JSON（旧版 hub 只认 JSON 包）；format=yaml 输出 YAML 容器
	name := "go-mon-templates-" + time.Now().Format("20060102-150405")
	if r.URL.Query().Get("format") == "yaml" {
		body, err := yaml.Marshal(out)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "export templates failed")
			return
		}
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.yaml"`)
		w.Header().Set("Content-Type", "application/x-yaml; charset=utf-8")
		_, _ = w.Write(body)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.json"`)
	writeJSON(w, http.StatusOK, out)
}

// handleImportTemplates 解析分享包并导入：
// 容器为 JSON 或 YAML（yaml.Unmarshal 兼容两者，旧版导出的 JSON 包照常导入）；
// 每条模板 YAML 先做完整校验；同名默认跳过，overwrite=true 覆盖更新。
// 新建/更新的模板同步触发器后统一 Reload。
func (s *Server) handleImportTemplates(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid bundle")
		return
	}
	var b templateBundle
	if err := yaml.Unmarshal(body, &b); err != nil {
		writeError(w, http.StatusBadRequest, "invalid bundle: not a JSON/YAML template container")
		return
	}
	overwrite := r.URL.Query().Get("overwrite") == "true"

	existing, err := s.store.ListTemplates(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "import: list templates failed")
		return
	}
	byName := map[string]int64{}
	for _, t := range existing {
		byName[t.Name] = t.ID
	}

	ctx := r.Context()
	res := templateImportResult{}
	changed := false
	for _, it := range b.Templates {
		name := strings.TrimSpace(it.Name)
		if name == "" || strings.TrimSpace(it.Yaml) == "" {
			continue
		}
		if _, err := template.Validate(it.Yaml); err != nil {
			res.Errors = append(res.Errors, "template "+name+": "+err.Error())
			continue
		}
		switch resolveImportAction(name, byName, overwrite) {
		case "create":
			id, err := s.store.CreateTemplate(ctx, name, it.Yaml)
			if err != nil {
				res.Errors = append(res.Errors, "template "+name+": "+err.Error())
				continue
			}
			byName[name] = id
			s.syncTemplateTriggers(ctx, domain.Template{ID: id, Name: name, Yaml: it.Yaml})
			res.Created++
			changed = true
		case "update":
			id := byName[name]
			if err := s.store.UpdateTemplate(ctx, id, it.Yaml); err != nil {
				res.Errors = append(res.Errors, "template "+name+": "+err.Error())
				continue
			}
			s.syncTemplateTriggers(ctx, domain.Template{ID: id, Name: name, Yaml: it.Yaml})
			res.Updated++
			changed = true
		default:
			res.Skipped++
		}
	}
	if changed {
		s.agentCtl.Reload()
	}
	writeJSON(w, http.StatusOK, res)
}
