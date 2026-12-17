package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"go-mon/internal/domain"
	"go-mon/internal/template"
)

// pgxNoRows 是 pgx 的"无结果行"哨兵错误。
var pgxNoRows = pgx.ErrNoRows

// TemplateInUseError 表示模板仍被设备挂载，不能删除。
type TemplateInUseError struct {
	DeviceName string
}

func (e *TemplateInUseError) Error() string {
	return fmt.Sprintf("template is still attached to device %q", e.DeviceName)
}

// 模板列清单（kind 按 yaml 解析物化到列，供前端按设备种类过滤挂载）。
const templateCols = `id, name, yaml, builtin, user_modified, kind, created_at, updated_at`

func scanTemplate(t *domain.Template) func(row pgx.Row) error {
	return func(row pgx.Row) error {
		return row.Scan(&t.ID, &t.Name, &t.Yaml, &t.Builtin, &t.UserModified, &t.Kind, &t.CreatedAt, &t.UpdatedAt)
	}
}

// templateKindFromYAML 从 YAML 提取 kind（解析失败返回空 = SNMP 模板）。
func templateKindFromYAML(yamlText string) string {
	if f, err := template.Parse(yamlText); err == nil {
		return f.Kind
	}
	return ""
}

// ListTemplates 返回全部模板。
func (s *Store) ListTemplates(ctx context.Context) ([]domain.Template, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+templateCols+` FROM templates ORDER BY builtin DESC, id
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: list templates: %w", err)
	}
	defer rows.Close()

	var out []domain.Template
	for rows.Next() {
		var t domain.Template
		if err := rows.Scan(&t.ID, &t.Name, &t.Yaml, &t.Builtin, &t.UserModified, &t.Kind, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, fmt.Errorf("storage: scan template: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// GetTemplate 返回单个模板；不存在返回 ErrNotFound。
func (s *Store) GetTemplate(ctx context.Context, id int64) (domain.Template, error) {
	var t domain.Template
	err := s.pool.QueryRow(ctx, `
		SELECT `+templateCols+` FROM templates WHERE id = $1
	`, id).Scan(&t.ID, &t.Name, &t.Yaml, &t.Builtin, &t.UserModified, &t.Kind, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, pgxNoRows) {
		return domain.Template{}, ErrNotFound
	}
	if err != nil {
		return domain.Template{}, fmt.Errorf("storage: get template: %w", err)
	}
	return t, nil
}

// CreateTemplate 插入自定义模板并返回 ID。
func (s *Store) CreateTemplate(ctx context.Context, name, yamlText string) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO templates (name, yaml, builtin, kind) VALUES ($1, $2, false, $3) RETURNING id
	`, name, yamlText, templateKindFromYAML(yamlText)).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("storage: create template: %w", err)
	}
	return id, nil
}

// UpdateTemplate 更新模板内容。内置模板同样允许编辑（对齐 Zabbix：内置 =
// 部署时预置，仍可定制），更新即置 user_modified——启动同步不再用发布物
// 覆盖该模板，用户的修改在重启/升级后保留；自定义模板不受该标记影响。
func (s *Store) UpdateTemplate(ctx context.Context, id int64, yamlText string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE templates SET yaml = $2, kind = $3, updated_at = now(), user_modified = builtin WHERE id = $1
	`, id, yamlText, templateKindFromYAML(yamlText))
	if err != nil {
		return fmt.Errorf("storage: update template: %w", err)
	}
	return nil
}

// DeletedBuiltinTemplatesSettingKey 是已删除内置模板的墓碑登记（settings 表，
// JSON 名单）：内置模板是启动 seed 的，不登记的话删除后重启即复活。
const DeletedBuiltinTemplatesSettingKey = "builtin_templates_deleted"

// DeletedBuiltinTemplateNames 返回已删除内置模板的名字集合（无登记返回空集）。
func (s *Store) DeletedBuiltinTemplateNames(ctx context.Context) (map[string]bool, error) {
	out := map[string]bool{}
	v, err := s.GetSetting(ctx, DeletedBuiltinTemplatesSettingKey)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return out, nil
		}
		return nil, fmt.Errorf("storage: load deleted builtin templates: %w", err)
	}
	var names []string
	if err := json.Unmarshal([]byte(v), &names); err != nil {
		return nil, fmt.Errorf("storage: parse deleted builtin templates: %w", err)
	}
	for _, n := range names {
		out[n] = true
	}
	return out, nil
}

// markBuiltinTemplateDeleted 追加内置模板删除墓碑（幂等）。
func (s *Store) markBuiltinTemplateDeleted(ctx context.Context, name string) error {
	names, err := s.DeletedBuiltinTemplateNames(ctx)
	if err != nil {
		return err
	}
	if names[name] {
		return nil
	}
	list := make([]string, 0, len(names)+1)
	for n := range names {
		list = append(list, n)
	}
	list = append(list, name)
	buf, err := json.Marshal(list)
	if err != nil {
		return fmt.Errorf("storage: encode deleted builtin templates: %w", err)
	}
	if err := s.SetSetting(ctx, DeletedBuiltinTemplatesSettingKey, string(buf)); err != nil {
		return fmt.Errorf("storage: save deleted builtin templates: %w", err)
	}
	return nil
}

// DeleteTemplate 删除模板；仍被设备挂载的模板拒绝删除。内置模板同样允许删除
// （对齐 Zabbix），删除时登记墓碑——内置模板由启动 seed 保障存在，不登记的话
// 重启即复活。删除后想恢复官方版本：从 settings 删除墓碑名单后重启即可。
func (s *Store) DeleteTemplate(ctx context.Context, id int64) error {
	t, err := s.GetTemplate(ctx, id)
	if err != nil {
		return err
	}
	var deviceName string
	err = s.pool.QueryRow(ctx, `
		SELECT d.name FROM devices d WHERE d.template_ids @> ARRAY[$1::bigint] LIMIT 1
	`, id).Scan(&deviceName)
	if err == nil {
		return &TemplateInUseError{DeviceName: deviceName}
	}
	if !errors.Is(err, pgxNoRows) {
		return fmt.Errorf("storage: check template usage: %w", err)
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM templates WHERE id = $1`, id); err != nil {
		return fmt.Errorf("storage: delete template: %w", err)
	}
	if t.Builtin {
		if err := s.markBuiltinTemplateDeleted(ctx, t.Name); err != nil {
			return fmt.Errorf("storage: mark builtin template deleted: %w", err)
		}
	}
	return nil
}

// GetTemplatesByIDs 按主键集合加载模板（保持传入顺序）。
func (s *Store) GetTemplatesByIDs(ctx context.Context, ids []int64) ([]domain.Template, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+templateCols+`
		FROM templates WHERE id = ANY($1)
	`, ids)
	if err != nil {
		return nil, fmt.Errorf("storage: get templates: %w", err)
	}
	defer rows.Close()

	byID := map[int64]domain.Template{}
	for rows.Next() {
		var t domain.Template
		if err := rows.Scan(&t.ID, &t.Name, &t.Yaml, &t.Builtin, &t.UserModified, &t.Kind, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, fmt.Errorf("storage: scan template: %w", err)
		}
		byID[t.ID] = t
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate templates: %w", err)
	}
	out := make([]domain.Template, 0, len(ids))
	for _, id := range ids {
		if t, ok := byID[id]; ok {
			out = append(out, t)
		}
	}
	return out, nil
}

// SyncBuiltinTemplates 将内置模板写入 templates 表（不存在则插入；存在时按
// user_modified 语义决定是否随发布物对齐，见函数内注释）。
func (s *Store) SyncBuiltinTemplates(ctx context.Context, files map[string]string) error {
	for name, yamlText := range files {
		// 同名冲突语义（对齐 Zabbix「内置 = 预置，仍可定制」）：
		//   - 非内置同名用户模板 → 转为内置身份并对齐内容（存量固化）；
		//   - 内置且未被用户定制 → 内容随发布物对齐（官方模板升级照常进入）；
		//   - 内置且已被用户定制（user_modified）→ 跳过，用户修改重启/升级后保留。
		tag, err := s.pool.Exec(ctx, `
			INSERT INTO templates (name, yaml, builtin, kind) VALUES ($1, $2, true, $3)
			ON CONFLICT (name) DO UPDATE
			SET yaml = EXCLUDED.yaml, builtin = true, kind = EXCLUDED.kind, updated_at = now()
			WHERE NOT templates.builtin
			   OR (NOT templates.user_modified
			       AND (templates.yaml <> EXCLUDED.yaml OR templates.kind <> EXCLUDED.kind))
		`, name, yamlText, templateKindFromYAML(yamlText))
		if err != nil {
			return fmt.Errorf("storage: sync builtin template %q: %w", name, err)
		}
		_ = tag
	}
	return nil
}
