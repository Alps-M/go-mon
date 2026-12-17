package storage

// alerting.go：告警规则与事件的持久化操作。
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"go-mon/internal/domain"
)

// ListAlertRules 返回全部告警规则。
func (s *Store) ListAlertRules(ctx context.Context) ([]domain.AlertRule, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT r.id, r.name, r.group_name, r.symbol, r.operator, r.threshold, r.for_cycles,
		       r.severity, r.enabled, r.webhook_url, r.for_duration, r.expr, r.recovery_expr,
		       r.recovery_mode, r.manual_close, r.graph_window,
		       r.template_id, COALESCE(t.name, ''), r.created_at, r.updated_at
		FROM alert_rules r LEFT JOIN templates t ON t.id = r.template_id
		ORDER BY r.id
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: list alert rules: %w", err)
	}
	defer rows.Close()

	var out []domain.AlertRule
	for rows.Next() {
		var r domain.AlertRule
		if err := rows.Scan(&r.ID, &r.Name, &r.GroupName, &r.Symbol, &r.Operator,
			&r.Threshold, &r.ForCycles, &r.Severity, &r.Enabled, &r.WebhookURL,
			&r.ForDuration, &r.Expr, &r.RecoveryExpr, &r.RecoveryMode, &r.ManualClose, &r.GraphWindow,
			&r.TemplateID, &r.TemplateName,
			&r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, fmt.Errorf("storage: scan alert rule: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CreateAlertRule 插入告警规则并返回 ID。
func (s *Store) CreateAlertRule(ctx context.Context, r domain.AlertRule) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO alert_rules (name, group_name, symbol, operator, threshold, for_cycles, severity, enabled, webhook_url, for_duration, expr, recovery_expr, recovery_mode, manual_close, template_id, graph_window)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16) RETURNING id
	`, r.Name, r.GroupName, r.Symbol, r.Operator, r.Threshold, r.ForCycles, r.Severity, r.Enabled, r.WebhookURL,
		r.ForDuration, r.Expr, r.RecoveryExpr, r.RecoveryMode, r.ManualClose, r.TemplateID, r.GraphWindow).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("storage: create alert rule: %w", err)
	}
	return id, nil
}

// UpdateAlertRule 更新告警规则。
func (s *Store) UpdateAlertRule(ctx context.Context, id int64, r domain.AlertRule) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE alert_rules SET name=$2, group_name=$3, symbol=$4, operator=$5,
		                       threshold=$6, for_cycles=$7, severity=$8, enabled=$9,
		                       webhook_url=$10, for_duration=$11, expr=$12, recovery_expr=$13,
		                       recovery_mode=$14, manual_close=$15, template_id=$16, graph_window=$17, updated_at=now()
		WHERE id=$1
	`, id, r.Name, r.GroupName, r.Symbol, r.Operator, r.Threshold, r.ForCycles, r.Severity, r.Enabled, r.WebhookURL,
		r.ForDuration, r.Expr, r.RecoveryExpr, r.RecoveryMode, r.ManualClose, r.TemplateID, r.GraphWindow)
	if err != nil {
		return fmt.Errorf("storage: update alert rule: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteAlertRule 删除告警规则（事件级联删除）。
func (s *Store) DeleteAlertRule(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM alert_rules WHERE id=$1`, id)
	if err != nil {
		return fmt.Errorf("storage: delete alert rule: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// TemplateTriggerRule 是待同步进 alert_rules 的一条模板触发器。
// 由 template 包从 YAML triggers 段生成（表达式已完成校验）。
// Deprecated: 结构已上移至 domain.TemplateTriggerRule（避免存储/模板循环依赖）。
type TemplateTriggerRule = domain.TemplateTriggerRule

// SyncTemplateTriggers 将模板 YAML 的 triggers 段同步为告警规则：
//   - 按 trigger_key upsert（幂等，多次保存模板结果一致）
//   - 存量同名（trigger_key 为空的旧模板关联规则）自动收编为同步管辖
//   - 本次未出现的 key 删除（模板里删掉触发器即联动删除规则及其事件，级联）
//   - trigger_key 为空且名称不匹配的规则视为手动创建，不受同步管辖
//
// 语义对齐 Zabbix：触发器定义在模板上，随模板编辑自动生效。
func (s *Store) SyncTemplateTriggers(ctx context.Context, templateID int64, templateName string, rules []TemplateTriggerRule) error {
	desired := map[string]TemplateTriggerRule{}
	for _, r := range rules {
		desired[r.Key] = r
	}
	// 读出该模板当前全部关联规则（含 trigger_key 为空的旧版本规则）。
	type existing struct {
		id         int64
		triggerKey string
		name       string
	}
	rows, err := s.pool.Query(ctx, `SELECT id, trigger_key, name FROM alert_rules WHERE template_id = $1`, templateID)
	if err != nil {
		return fmt.Errorf("storage: sync template triggers: %w", err)
	}
	list := []existing{}
	for rows.Next() {
		var e existing
		if err := rows.Scan(&e.id, &e.triggerKey, &e.name); err != nil {
			rows.Close()
			return fmt.Errorf("storage: sync template triggers scan: %w", err)
		}
		list = append(list, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: sync template triggers: %w", err)
	}

	upsertRule := func(ruleID int64, r TemplateTriggerRule) error {
		_, err := s.pool.Exec(ctx, `
			UPDATE alert_rules SET name=$2, group_name=$3, symbol=$4, operator=$5, threshold=$6,
				for_cycles=1, severity=$7, enabled=$8, webhook_url='', for_duration=$9,
				expr=$10, recovery_expr=$11, recovery_mode=$12, manual_close=$13, trigger_key=$14, graph_window=$15, updated_at=now()
			WHERE id=$1
		`, ruleID, r.Name, r.DerivedGroup, r.DerivedSymbol, domain.AlertOpGT, 0,
			r.Severity, r.Enabled, r.ForDuration, r.Expr, r.RecoveryExpr, r.RecoveryMode, r.ManualClose, r.Key, r.GraphWindow)
		if err != nil {
			return fmt.Errorf("storage: sync template trigger %q: %w", r.Key, err)
		}
		return nil
	}
	insertRule := func(r TemplateTriggerRule) (int64, error) {
		var id int64
		err := s.pool.QueryRow(ctx, `
			INSERT INTO alert_rules (name, group_name, symbol, operator, threshold, for_cycles, severity, enabled,
				for_duration, expr, recovery_expr, recovery_mode, manual_close, template_id, trigger_key, graph_window)
			VALUES ($1, $2, $3, $4, 0, 1, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14) RETURNING id
		`, r.Name, r.DerivedGroup, r.DerivedSymbol, domain.AlertOpGT, r.Severity, r.Enabled,
			r.ForDuration, r.Expr, r.RecoveryExpr, r.RecoveryMode, r.ManualClose, templateID, r.Key, r.GraphWindow).Scan(&id)
		if err != nil {
			return 0, fmt.Errorf("storage: sync template trigger insert %q: %w", r.Key, err)
		}
		return id, nil
	}

	pending := map[string]TemplateTriggerRule{}
	for k, r := range desired {
		pending[k] = r
	}
	for _, e := range list {
		if e.triggerKey != "" {
			// 已有 KEY 的同步规则：在 desired 中则更新（保留事件历史），否则删除。
			if r, ok := pending[e.triggerKey]; ok {
				if err := upsertRule(e.id, r); err != nil {
					return err
				}
				delete(pending, e.triggerKey)
			} else {
				if _, err := s.pool.Exec(ctx, `DELETE FROM alert_rules WHERE id=$1`, e.id); err != nil {
					return fmt.Errorf("storage: sync template trigger delete %q: %w", e.triggerKey, err)
				}
			}
			continue
		}
		// 旧版本手工规则的收编：名称命中待同步触发器的 name 时升级为同步管辖。
		if _, ok := pending[e.name]; ok && desired[e.name].Name == e.name {
			if err := upsertRule(e.id, desired[e.name]); err != nil {
				return err
			}
			delete(pending, e.name)
		}
	}
	for _, r := range pending {
		if _, err := insertRule(r); err != nil {
			return err
		}
	}
	return s.syncRuleDeps(ctx, templateID, desired)
}

// syncRuleDeps 按模板触发器的 depends_on 定义全量重建该模板规则的依赖关系
// （alert_rule_deps：下游 rule_id → 上游 rule_id）。引用已在 template 包归一化
// 为 Key；先清该模板全部规则的旧依赖再批量插入，保证多次同步幂等。
func (s *Store) syncRuleDeps(ctx context.Context, templateID int64, desired map[string]TemplateTriggerRule) error {
	rows, err := s.pool.Query(ctx, `SELECT id, trigger_key FROM alert_rules WHERE template_id=$1 AND trigger_key <> ''`, templateID)
	if err != nil {
		return fmt.Errorf("storage: sync rule deps: %w", err)
	}
	idByKey := map[string]int64{}
	for rows.Next() {
		var id int64
		var key string
		if err := rows.Scan(&id, &key); err != nil {
			rows.Close()
			return fmt.Errorf("storage: sync rule deps scan: %w", err)
		}
		idByKey[key] = id
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: sync rule deps: %w", err)
	}
	type depEdge struct{ ruleID, depID int64 }
	edges := []depEdge{}
	for key, r := range desired {
		if len(r.DependsOn) == 0 {
			continue
		}
		rid, ok := idByKey[key]
		if !ok {
			continue
		}
		for _, depKey := range r.DependsOn {
			did, ok := idByKey[depKey]
			if !ok || did == rid {
				continue
			}
			edges = append(edges, depEdge{rid, did})
		}
	}
	if _, err := s.pool.Exec(ctx,
		`DELETE FROM alert_rule_deps WHERE rule_id IN (SELECT id FROM alert_rules WHERE template_id=$1)`, templateID); err != nil {
		return fmt.Errorf("storage: sync rule deps clear: %w", err)
	}
	if len(edges) == 0 {
		return nil
	}
	b := &pgx.Batch{}
	for _, e := range edges {
		b.Queue(`INSERT INTO alert_rule_deps (rule_id, depends_on) VALUES ($1,$2) ON CONFLICT DO NOTHING`, e.ruleID, e.depID)
	}
	if err := s.pool.SendBatch(ctx, b).Close(); err != nil {
		return fmt.Errorf("storage: sync rule deps insert: %w", err)
	}
	return nil
}

// ListAlertRuleDeps 返回触发器依赖图：rule_id → 上游规则 ID 列表（引擎每轮加载）。
func (s *Store) ListAlertRuleDeps(ctx context.Context) (map[int64][]int64, error) {
	rows, err := s.pool.Query(ctx, `SELECT rule_id, depends_on FROM alert_rule_deps`)
	if err != nil {
		return nil, fmt.Errorf("storage: list alert rule deps: %w", err)
	}
	defer rows.Close()
	out := map[int64][]int64{}
	for rows.Next() {
		var ruleID, depID int64
		if err := rows.Scan(&ruleID, &depID); err != nil {
			return nil, fmt.Errorf("storage: scan alert rule dep: %w", err)
		}
		out[ruleID] = append(out[ruleID], depID)
	}
	return out, rows.Err()
}

// HasFiringEvents 判断给定规则集合中是否存在 firing 状态事件（依赖抑制判定：
// 上游触发器仍处于问题状态时，下游命中不发送通知，事件照常记录）。
func (s *Store) HasFiringEvents(ctx context.Context, ruleIDs []int64) (bool, error) {
	if len(ruleIDs) == 0 {
		return false, nil
	}
	var n int
	err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM alert_events WHERE state='firing' AND rule_id = ANY($1)`, ruleIDs).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("storage: has firing events: %w", err)
	}
	return n > 0, nil
}

// DeleteOrphanManualRules 清理模板下「无 trigger_key 且名称不在当前触发器定义中」的
// 孤儿手工规则。背景：旧版本允许在内置模板上添加触发器且未记录 trigger_key，升级
// 后模板 YAML 被发布物对齐——这些规则在页面（读 YAML）中不可见，却仍会被引擎加载
// 触发（用户报告的"页面不显示但实际告警"）。仅对内置模板调用：自定义模板的手工
// 规则不受影响。返回删除条数。
func (s *Store) DeleteOrphanManualRules(ctx context.Context, templateID int64, keepNames []string) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM alert_rules
		WHERE template_id = $1 AND COALESCE(trigger_key, '') = '' AND NOT (name = ANY($2))
	`, templateID, keepNames)
	if err != nil {
		return 0, fmt.Errorf("storage: delete orphan manual rules: %w", err)
	}
	return tag.RowsAffected(), nil
}

// DeleteTemplateTriggerRules 删除模板的全部同步触发器（模板删除时联动，
// 与 Zabbix 删除模板连带删除触发器一致）。
func (s *Store) DeleteTemplateTriggerRules(ctx context.Context, templateID int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM alert_rules WHERE template_id = $1 AND trigger_key <> ''`, templateID)
	if err != nil {
		return fmt.Errorf("storage: delete template trigger rules: %w", err)
	}
	return nil
}

// DeleteDanglingAlertRules 删除模板已不存在（template_id IS NULL）的悬空规则，
// 其未决事件随外键级联清除。触发器一律定义在模板上，template_id 外键为
// ON DELETE SET NULL——旧版本模板删除路径可能残留此类规则，它们会以旧的
// 「跨设备评估」语义对所有设备持续告警且永不恢复（2026-11 修复）。启动幂等清理。
func (s *Store) DeleteDanglingAlertRules(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM alert_rules WHERE template_id IS NULL`)
	if err != nil {
		return 0, fmt.Errorf("storage: delete dangling alert rules: %w", err)
	}
	return tag.RowsAffected(), nil
}

// UpsertAlertEvent 创建或更新告警事件状态。
// state 变为 firing 时重置 started_at；resolved 时填 resolved_at 并清通知计数。
func (s *Store) UpsertAlertEvent(ctx context.Context, e domain.AlertEvent) error {
	valueJSON, err := json.Marshal(e.Value)
	if err != nil {
		return fmt.Errorf("storage: encode alert value: %w", err)
	}
	var valuePtr *float64
	if err := json.Unmarshal(valueJSON, &valuePtr); err != nil {
		return fmt.Errorf("storage: decode alert value: %w", err)
	}
	// 状态变化时重置对应字段：firing 重置 started_at；resolved 清通知计数并填 resolved_at。
	_, err = s.pool.Exec(ctx, `
		INSERT INTO alert_events (rule_id, device_id, series_key, state, value, started_at, notify_count, last_notified_at)
		VALUES ($1, $2, $3, $4, $5, now(), 0, NULL)
		ON CONFLICT (rule_id, series_key) DO UPDATE
		SET state = EXCLUDED.state, value = EXCLUDED.value,
		    started_at = CASE WHEN EXCLUDED.state = 'firing' AND alert_events.state <> 'firing' THEN now() ELSE alert_events.started_at END,
		    resolved_at = CASE WHEN EXCLUDED.state = 'resolved' THEN now() ELSE NULL END,
		    notify_count = CASE WHEN EXCLUDED.state = 'firing' AND alert_events.state <> 'firing' THEN 0 ELSE alert_events.notify_count END,
		    last_notified_at = CASE WHEN EXCLUDED.state = 'firing' AND alert_events.state <> 'firing' THEN NULL ELSE alert_events.last_notified_at END
	`, e.RuleID, e.DeviceID, e.SeriesKey, e.State, valuePtr)
	if err != nil {
		return fmt.Errorf("storage: upsert alert event: %w", err)
	}
	return nil
}

// MarkAlertNotified 更新事件的通知时间与计数（send_interval 重复发送后调用）。
func (s *Store) MarkAlertNotified(ctx context.Context, ruleID int64, seriesKey string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE alert_events SET last_notified_at = now(), notify_count = notify_count + 1
		WHERE rule_id = $1 AND series_key = $2 AND state = 'firing'
	`, ruleID, seriesKey)
	if err != nil {
		return fmt.Errorf("storage: mark alert notified: %w", err)
	}
	return nil
}

// ResolveAlertEvent 手动关闭问题（Zabbix manual close）：状态置 resolved。
// 行不存在时返回 ErrNotFound；区别在调用方由引擎内存记账防重发。
func (s *Store) ResolveAlertEvent(ctx context.Context, ruleID int64, seriesKey string) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE alert_events SET state = 'resolved', resolved_at = now()
		WHERE rule_id = $1 AND series_key = $2 AND state <> 'resolved'
	`, ruleID, seriesKey)
	if err != nil {
		return fmt.Errorf("storage: resolve alert event: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteAlertEventsForTemplates 删除设备上属于指定模板（已移除挂载）的告警记录。
// Zabbix 语义：模板取消链接后其触发器不再评估，指标不再更新，存量问题会永久悬空——
// 按项目约定直接删除这些记录（活跃问题与历史一并清除，不在历史视图残留），而非归档。
func (s *Store) DeleteAlertEventsForTemplates(ctx context.Context, deviceID int64, templateIDs []int64) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM alert_events
		WHERE device_id = $1
		  AND rule_id IN (SELECT id FROM alert_rules WHERE template_id = ANY($2))
	`, deviceID, templateIDs)
	if err != nil {
		return 0, fmt.Errorf("storage: delete alert events for templates: %w", err)
	}
	return tag.RowsAffected(), nil
}

// DeleteAlertEvent 删除一条告警记录（历史视图手动删除）。仅允许删除已恢复
// （resolved）的记录——活跃问题走确认/手动关闭链路，不在此删除。
func (s *Store) DeleteAlertEvent(ctx context.Context, id int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM alert_events WHERE id=$1 AND state='resolved'`, id)
	if err != nil {
		return false, fmt.Errorf("storage: delete alert event: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// CountResolvedAlertEvents 返回已恢复告警事件总数（历史页签预取计数用）。
// deviceIDs 非空时仅统计这些设备（数据面 scope 与历史列表口径一致）。
func (s *Store) CountResolvedAlertEvents(ctx context.Context, deviceIDs []int64) (int64, error) {
	var n int64
	q := `SELECT count(*) FROM alert_events WHERE state = 'resolved'`
	args := []any{}
	if len(deviceIDs) > 0 {
		q += ` AND device_id = ANY($1)`
		args = append(args, deviceIDs)
	}
	if err := s.pool.QueryRow(ctx, q, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("storage: count resolved alerts: %w", err)
	}
	return n, nil
}

// ListActiveAlerts 返回所有 pending 或 firing 状态的告警事件。
func (s *Store) ListActiveAlerts(ctx context.Context) ([]domain.AlertEvent, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, rule_id, device_id, series_key, state, value, started_at, resolved_at, last_notified_at, notify_count,
		       ack_by, ack_at, ack_note
		FROM alert_events WHERE state IN ('pending', 'firing') ORDER BY started_at DESC
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: list active alerts: %w", err)
	}
	defer rows.Close()

	var out []domain.AlertEvent
	for rows.Next() {
		var e domain.AlertEvent
		if err := rows.Scan(&e.ID, &e.RuleID, &e.DeviceID, &e.SeriesKey, &e.State,
			&e.Value, &e.StartedAt, &e.ResolvedAt, &e.LastNotifiedAt, &e.NotifyCount,
			&e.AckBy, &e.AckAt, &e.AckNote); err != nil {
			return nil, fmt.Errorf("storage: scan alert event: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ListResolvedAlerts 返回已恢复的历史告警事件（最近恢复的在前，limit 限制条数，
// <=0 时默认 200——历史事件只增不减，避免全表拉取）。
func (s *Store) ListResolvedAlerts(ctx context.Context, limit int) ([]domain.AlertEvent, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, rule_id, device_id, series_key, state, value, started_at, resolved_at, last_notified_at, notify_count,
		       ack_by, ack_at, ack_note
		FROM alert_events WHERE state = 'resolved' ORDER BY resolved_at DESC LIMIT $1
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("storage: list resolved alerts: %w", err)
	}
	defer rows.Close()
	var out []domain.AlertEvent
	for rows.Next() {
		var e domain.AlertEvent
		if err := rows.Scan(&e.ID, &e.RuleID, &e.DeviceID, &e.SeriesKey, &e.State,
			&e.Value, &e.StartedAt, &e.ResolvedAt, &e.LastNotifiedAt, &e.NotifyCount,
			&e.AckBy, &e.AckAt, &e.AckNote); err != nil {
			return nil, fmt.Errorf("storage: scan alert event: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ListAlertEventsInWindow 返回与 [from, to] 时间窗相交的告警事件（图表告警标记
// annotations 视图，F-1）：started_at ≤ to 且（未恢复事件视为延伸至今恒相交；
// 已恢复 → resolved_at ≥ from）。LEFT JOIN alert_rules 带出规则名与严重级别，
// 供前端标记着色与悬停标题；limit 兜底防风暴期全量拉取（新事件优先）。
func (s *Store) ListAlertEventsInWindow(ctx context.Context, deviceID int64, from, to time.Time, limit int) ([]domain.AlertEvent, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := s.pool.Query(ctx, `
		SELECT e.id, e.rule_id, e.device_id, e.series_key, e.state, e.value, e.started_at, e.resolved_at,
		       e.last_notified_at, e.notify_count, e.ack_by, e.ack_at, e.ack_note,
		       COALESCE(r.name, ''), COALESCE(r.severity, '')
		FROM alert_events e
		LEFT JOIN alert_rules r ON r.id = e.rule_id
		WHERE e.device_id = $1 AND e.started_at <= $3
		  AND (e.resolved_at IS NULL OR e.resolved_at >= $2)
		ORDER BY e.started_at DESC LIMIT $4
	`, deviceID, from, to, limit)
	if err != nil {
		return nil, fmt.Errorf("storage: list alert events in window: %w", err)
	}
	defer rows.Close()
	var out []domain.AlertEvent
	for rows.Next() {
		var e domain.AlertEvent
		if err := rows.Scan(&e.ID, &e.RuleID, &e.DeviceID, &e.SeriesKey, &e.State,
			&e.Value, &e.StartedAt, &e.ResolvedAt, &e.LastNotifiedAt, &e.NotifyCount,
			&e.AckBy, &e.AckAt, &e.AckNote, &e.RuleName, &e.Severity); err != nil {
			return nil, fmt.Errorf("storage: scan alert event: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// AcknowledgeAlertEvent 记录人工确认（认领人/时间/备注），不改变事件状态。
func (s *Store) AcknowledgeAlertEvent(ctx context.Context, id int64, by, note string) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE alert_events SET ack_by=$2, ack_at=now(), ack_note=$3
		WHERE id=$1 AND state IN ('pending', 'firing')
	`, id, by, note)
	if err != nil {
		return fmt.Errorf("storage: acknowledge alert event: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListAlertMaintenances 返回静默窗口（未过期在前按结束时间升序，已过期在后）。
func (s *Store) ListAlertMaintenances(ctx context.Context) ([]domain.AlertMaintenance, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, scope_type, scope_id, scope_name, start_at, end_at,
		       COALESCE(repeat_mode, ''), repeat_until, note, created_by, created_at
		FROM alert_maintenances ORDER BY (end_at >= now()) DESC, end_at ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: list alert maintenances: %w", err)
	}
	defer rows.Close()

	var out []domain.AlertMaintenance
	for rows.Next() {
		var m domain.AlertMaintenance
		if err := rows.Scan(&m.ID, &m.ScopeType, &m.ScopeID, &m.ScopeName, &m.StartAt, &m.EndAt,
			&m.RepeatMode, &m.RepeatUntil, &m.Note, &m.CreatedBy, &m.CreatedAt); err != nil {
			return nil, fmt.Errorf("storage: scan alert maintenance: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// CreateAlertMaintenance 新增静默窗口。
func (s *Store) CreateAlertMaintenance(ctx context.Context, m domain.AlertMaintenance) (int64, time.Time, error) {
	var id int64
	var createdAt time.Time
	err := s.pool.QueryRow(ctx, `
		INSERT INTO alert_maintenances (scope_type, scope_id, scope_name, start_at, end_at, repeat_mode, repeat_until, note, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id, created_at
	`, m.ScopeType, m.ScopeID, m.ScopeName, m.StartAt, m.EndAt, m.RepeatMode, m.RepeatUntil, m.Note, m.CreatedBy).Scan(&id, &createdAt)
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("storage: create alert maintenance: %w", err)
	}
	return id, createdAt, nil
}

// DeleteAlertMaintenance 删除静默窗口（立即恢复通知）。
func (s *Store) DeleteAlertMaintenance(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM alert_maintenances WHERE id=$1`, id)
	if err != nil {
		return fmt.Errorf("storage: delete alert maintenance: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// IsAlertSilenced 判断 ruleID/deviceID 是否命中任一静默窗口（引擎发送前调用）。
// 候选行在 SQL 侧按 scope 与粗时间过滤（一次性窗口要求未结束；循环窗口不限，
// 因其 end_at 只是首个窗口的结束时刻），精确判定交给 domain.MaintenanceActive
// 的锚点算法（daily/weekly 回推最近一次开窗时刻）。
func (s *Store) IsAlertSilenced(ctx context.Context, ruleID, deviceID int64) (bool, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT start_at, end_at, COALESCE(repeat_mode, ''), repeat_until
		FROM alert_maintenances
		WHERE ((scope_type = 'device' AND scope_id = $1) OR (scope_type = 'rule' AND scope_id = $2))
		  AND (end_at >= now() OR COALESCE(repeat_mode, '') <> '')
	`, deviceID, ruleID)
	if err != nil {
		return false, fmt.Errorf("storage: check alert silenced: %w", err)
	}
	defer rows.Close()
	now := time.Now()
	for rows.Next() {
		var m domain.AlertMaintenance
		if err := rows.Scan(&m.StartAt, &m.EndAt, &m.RepeatMode, &m.RepeatUntil); err != nil {
			return false, fmt.Errorf("storage: scan alert silenced: %w", err)
		}
		if domain.MaintenanceActive(m, now) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// GetCurrentValuesForSymbol 返回匹配 group+symbol 的全部实时值。
func (s *Store) GetCurrentValuesForSymbol(ctx context.Context, groupName, symbol string) ([]CurrentValue, error) {
	query := `SELECT series_key, device_id, value, COALESCE(text_value, ''), labels, ts FROM current_value WHERE 1=1`
	if groupName != "" {
		query += fmt.Sprintf(` AND series_key LIKE '%%/%s/%%'`, groupName)
	}
	if symbol != "" {
		query += fmt.Sprintf(` AND series_key LIKE '%%/%s'`, symbol)
	}
	query += ` ORDER BY series_key`

	rows, err := s.pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("storage: get values for symbol: %w", err)
	}
	defer rows.Close()

	var out []CurrentValue
	for rows.Next() {
		var cv CurrentValue
		var labels []byte
		if err := rows.Scan(&cv.SeriesKey, &cv.DeviceID, &cv.Value, &cv.TextValue, &labels, &cv.TS); err != nil {
			return nil, fmt.Errorf("storage: scan current value: %w", err)
		}
		if err := json.Unmarshal(labels, &cv.Labels); err != nil {
			cv.Labels = map[string]string{}
		}
		out = append(out, cv)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// 告警渠道 CRUD
// ---------------------------------------------------------------------------

// ListAlertChannels 返回全部告警渠道。
func (s *Store) ListAlertChannels(ctx context.Context) ([]domain.AlertChannel, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, type, config,
	       msg_problem_title, msg_problem_body, msg_recovery_title, msg_recovery_body, msg_update_title, msg_update_body,
	       attach_graph, enabled, created_at, updated_at
		FROM alert_channels ORDER BY id
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: list alert channels: %w", err)
	}
	defer rows.Close()
	var out []domain.AlertChannel
	for rows.Next() {
		var c domain.AlertChannel
		var cfg []byte
		if err := rows.Scan(&c.ID, &c.Name, &c.Type, &cfg,
			&c.MsgProblemTitle, &c.MsgProblemBody, &c.MsgRecoveryTitle, &c.MsgRecoveryBody, &c.MsgUpdateTitle, &c.MsgUpdateBody,
			&c.AttachGraph, &c.Enabled, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, fmt.Errorf("storage: scan alert channel: %w", err)
		}
		if err := json.Unmarshal(cfg, &c.Config); err != nil {
			c.Config = domain.ChannelConfig{}
		}
		// 敏感字段解密（enc:v1: → 明文）：本方法供引擎发送/报表发送/API 列表共用——
		// 引擎若拿到密文密码，SMTP auth 会报 535（测试路径 GetAlertChannel 已解密，
		// 出现「测试成功但真实告警 535」的错位）。API 回显在上层 MaskAlertChannel 掩码。
		s.decryptChannelConfig(&c)
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetAlertChannel 返回单个渠道。
func (s *Store) GetAlertChannel(ctx context.Context, id int64) (domain.AlertChannel, error) {
	var c domain.AlertChannel
	var cfg []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id, name, type, config,
		       msg_problem_title, msg_problem_body, msg_recovery_title, msg_recovery_body, msg_update_title, msg_update_body,
		       attach_graph, enabled, created_at, updated_at
		FROM alert_channels WHERE id=$1
	`, id).Scan(&c.ID, &c.Name, &c.Type, &cfg,
		&c.MsgProblemTitle, &c.MsgProblemBody, &c.MsgRecoveryTitle, &c.MsgRecoveryBody, &c.MsgUpdateTitle, &c.MsgUpdateBody,
		&c.AttachGraph, &c.Enabled, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return c, fmt.Errorf("storage: get alert channel: %w", err)
	}
	if err := json.Unmarshal(cfg, &c.Config); err != nil {
		c.Config = domain.ChannelConfig{}
	}
	s.decryptChannelConfig(&c) // 发送/测试使用明文
	return c, nil
}

// CreateAlertChannel 插入渠道。
func (s *Store) CreateAlertChannel(ctx context.Context, c domain.AlertChannel) (int64, error) {
	s.encryptChannelConfig(&c, domain.AlertChannel{Config: domain.ChannelConfig{}})
	cfg, err := json.Marshal(c.Config)
	if err != nil {
		return 0, fmt.Errorf("storage: encode channel config: %w", err)
	}
	var id int64
	err = s.pool.QueryRow(ctx, `
		INSERT INTO alert_channels (name, type, config,
			msg_problem_title, msg_problem_body, msg_recovery_title, msg_recovery_body, msg_update_title, msg_update_body, attach_graph, enabled)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING id
	`, c.Name, c.Type, cfg,
		c.MsgProblemTitle, c.MsgProblemBody, c.MsgRecoveryTitle, c.MsgRecoveryBody, c.MsgUpdateTitle, c.MsgUpdateBody,
		c.AttachGraph, c.Enabled).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("storage: create alert channel: %w", err)
	}
	return id, nil
}

// UpdateAlertChannel 更新渠道。
func (s *Store) UpdateAlertChannel(ctx context.Context, id int64, c domain.AlertChannel) error {
	// 掩码提交（******）= 保留旧值：old 为解密后的明文视图，
	// 掩码命中时回填明文再整体加密（不能回填掩码本身）。
	old, gerr := s.GetAlertChannel(ctx, id)
	masked := domain.AlertChannel{Type: c.Type, Config: domain.ChannelConfig{}}
	if gerr == nil {
		masked = old
	}
	s.encryptChannelConfig(&c, masked)
	cfg, err := json.Marshal(c.Config)
	if err != nil {
		return fmt.Errorf("storage: encode channel config: %w", err)
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE alert_channels SET name=$2, type=$3, config=$4,
			msg_problem_title=$5, msg_problem_body=$6, msg_recovery_title=$7, msg_recovery_body=$8, msg_update_title=$9, msg_update_body=$10,
			attach_graph=$11, enabled=$12, updated_at=now()
		WHERE id=$1
	`, id, c.Name, c.Type, cfg,
		c.MsgProblemTitle, c.MsgProblemBody, c.MsgRecoveryTitle, c.MsgRecoveryBody, c.MsgUpdateTitle, c.MsgUpdateBody,
		c.AttachGraph, c.Enabled)
	if err != nil {
		return fmt.Errorf("storage: update alert channel: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteAlertChannel 删除渠道。
func (s *Store) DeleteAlertChannel(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM alert_channels WHERE id=$1`, id)
	if err != nil {
		return fmt.Errorf("storage: delete alert channel: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ---------------------------------------------------------------------------
// 告警动作 CRUD
// ---------------------------------------------------------------------------

// ListAlertActions 返回全部告警动作。
func (s *Store) ListAlertActions(ctx context.Context) ([]domain.AlertAction, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, match, channel_ids, send_interval, escalate_after, escalate_channel_ids,
	       msg_problem_title, msg_problem_body, msg_recovery_title, msg_recovery_body, msg_update_title, msg_update_body,
	       msg_title, msg_body, enabled, created_at, updated_at,
	       COALESCE(event_source, 'trigger'), COALESCE(conditions, '[]'::jsonb), COALESCE(calc_type, 'all'), COALESCE(operations, '[]'::jsonb)
		FROM alert_actions ORDER BY id
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: list alert actions: %w", err)
	}
	defer rows.Close()
	var out []domain.AlertAction
	for rows.Next() {
		var a domain.AlertAction
		var match, conds, ops []byte
		if err := rows.Scan(&a.ID, &a.Name, &match, &a.ChannelIDs, &a.SendInterval,
			&a.EscalateAfter, &a.EscalateChannelIDs,
			&a.MsgProblemTitle, &a.MsgProblemBody, &a.MsgRecoveryTitle, &a.MsgRecoveryBody, &a.MsgUpdateTitle, &a.MsgUpdateBody,
			&a.MsgTitle, &a.MsgBody, &a.Enabled, &a.CreatedAt, &a.UpdatedAt,
			&a.EventSource, &conds, &a.CalcType, &ops); err != nil {
			return nil, fmt.Errorf("storage: scan alert action: %w", err)
		}
		if err := json.Unmarshal(match, &a.Match); err != nil {
			a.Match = domain.ActionMatch{}
		}
		if err := json.Unmarshal(conds, &a.Conditions); err != nil || a.Conditions == nil {
			a.Conditions = []domain.ActionCondition{}
		}
		if err := json.Unmarshal(ops, &a.Operations); err != nil || a.Operations == nil {
			a.Operations = []domain.ActionOperation{}
		}
		if a.EventSource == "" {
			a.EventSource = domain.EventSourceTrigger
		}
		if a.CalcType == "" {
			a.CalcType = "all"
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// CreateAlertAction 插入动作。
// 新字段（event_source/conditions/calc_type/operations）为事实来源；
// 旧列同步写回兼容映射（channel_ids/send_interval/escalate_* 由 operations 合成）。
func (s *Store) CreateAlertAction(ctx context.Context, a domain.AlertAction) (int64, error) {
	match, conds, ops, legacy, err := marshalActionFields(a)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.pool.QueryRow(ctx, `
		INSERT INTO alert_actions (name, match, channel_ids, send_interval, escalate_after, escalate_channel_ids,
			msg_problem_title, msg_problem_body, msg_recovery_title, msg_recovery_body, msg_update_title, msg_update_body, msg_title, msg_body, enabled,
			event_source, conditions, calc_type, operations)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19) RETURNING id
	`, a.Name, match, legacy.channelIDs, legacy.sendInterval, legacy.escalateAfter, legacy.escalateChannelIDs,
		a.MsgProblemTitle, a.MsgProblemBody, a.MsgRecoveryTitle, a.MsgRecoveryBody, a.MsgUpdateTitle, a.MsgUpdateBody,
		a.MsgTitle, a.MsgBody, a.Enabled,
		a.EventSource, conds, a.CalcType, ops).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("storage: create alert action: %w", err)
	}
	return id, nil
}

// UpdateAlertAction 更新动作。
func (s *Store) UpdateAlertAction(ctx context.Context, id int64, a domain.AlertAction) error {
	match, conds, ops, legacy, err := marshalActionFields(a)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE alert_actions SET name=$2, match=$3, channel_ids=$4, send_interval=$5,
		                          escalate_after=$6, escalate_channel_ids=$7,
		                          msg_problem_title=$8, msg_problem_body=$9, msg_recovery_title=$10, msg_recovery_body=$11,
		                          msg_update_title=$12, msg_update_body=$13, msg_title=$14, msg_body=$15, enabled=$16,
		                          event_source=$17, conditions=$18, calc_type=$19, operations=$20, updated_at=now()
		WHERE id=$1
	`, id, a.Name, match, legacy.channelIDs, legacy.sendInterval, legacy.escalateAfter, legacy.escalateChannelIDs,
		a.MsgProblemTitle, a.MsgProblemBody, a.MsgRecoveryTitle, a.MsgRecoveryBody, a.MsgUpdateTitle, a.MsgUpdateBody,
		a.MsgTitle, a.MsgBody, a.Enabled,
		a.EventSource, conds, a.CalcType, ops)
	if err != nil {
		return fmt.Errorf("storage: update alert action: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// marshalActionFields 序列化动作的新旧两套字段：
// 旧列由 operations 合成回写（保证老版本读端/降级兼容），
// operations 为空时回填旧字段（纯旧数据更新不丢失原义）。
func marshalActionFields(a domain.AlertAction) (matchJSON, condsJSON, opsJSON []byte, legacy struct {
	channelIDs         []int64
	sendInterval       string
	escalateAfter      string
	escalateChannelIDs []int64
}, err error) {
	var m domain.ActionMatch
	matchJSON, err = json.Marshal(m)
	if err != nil {
		return nil, nil, nil, legacy, fmt.Errorf("storage: encode action match: %w", err)
	}
	if a.Conditions == nil {
		a.Conditions = []domain.ActionCondition{}
	}
	condsJSON, err = json.Marshal(a.Conditions)
	if err != nil {
		return nil, nil, nil, legacy, fmt.Errorf("storage: encode action conditions: %w", err)
	}
	if a.Operations == nil {
		a.Operations = []domain.ActionOperation{}
	}
	opsJSON, err = json.Marshal(a.Operations)
	if err != nil {
		return nil, nil, nil, legacy, fmt.Errorf("storage: encode action operations: %w", err)
	}
	legacy.channelIDs, legacy.sendInterval, legacy.escalateAfter, legacy.escalateChannelIDs = legacyFromOperations(a.Operations)
	if legacy.channelIDs == nil && len(a.ChannelIDs) > 0 {
		legacy.channelIDs = a.ChannelIDs
	}
	if legacy.sendInterval == "" && a.SendInterval != "" {
		legacy.sendInterval = a.SendInterval
	}
	if legacy.escalateAfter == "" && a.EscalateAfter != "" {
		legacy.escalateAfter = a.EscalateAfter
	}
	if legacy.escalateChannelIDs == nil && len(a.EscalateChannelIDs) > 0 {
		legacy.escalateChannelIDs = a.EscalateChannelIDs
	}
	// 旧列有 NOT NULL 约束：无对应操作步骤时写空数组而非 NULL。
	if legacy.channelIDs == nil {
		legacy.channelIDs = []int64{}
	}
	if legacy.escalateChannelIDs == nil {
		legacy.escalateChannelIDs = []int64{}
	}
	return matchJSON, condsJSON, opsJSON, legacy, nil
}

// legacyFromOperations 从操作列表合成旧列（首个立即步骤→channel_ids/send_interval；
// 首个延迟步骤→escalate_after/escalate_channel_ids）。
func legacyFromOperations(ops []domain.ActionOperation) (chIDs []int64, sendInterval, escalateAfter string, escIDs []int64) {
	for _, op := range ops {
		delay := strings.TrimSpace(op.Delay)
		if (delay == "" || delay == "0" || delay == "0s") && chIDs == nil {
			chIDs = op.ChannelIDs
			sendInterval = op.Interval
		} else if delay != "" && escalateAfter == "" {
			escalateAfter = delay
			escIDs = op.ChannelIDs
		}
	}
	return chIDs, sendInterval, escalateAfter, escIDs
}

// DeleteAlertAction 删除动作。
func (s *Store) DeleteAlertAction(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM alert_actions WHERE id=$1`, id)
	if err != nil {
		return fmt.Errorf("storage: delete alert action: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// GetAlertEvent 返回单条告警事件（按 rule+series_key 唯一）。
func (s *Store) GetAlertEvent(ctx context.Context, ruleID int64, seriesKey string) (*domain.AlertEvent, error) {
	var e domain.AlertEvent
	err := s.pool.QueryRow(ctx, `
		SELECT id, rule_id, device_id, series_key, state, value, started_at, resolved_at, last_notified_at, notify_count
		FROM alert_events WHERE rule_id=$1 AND series_key=$2
	`, ruleID, seriesKey).Scan(&e.ID, &e.RuleID, &e.DeviceID, &e.SeriesKey, &e.State,
		&e.Value, &e.StartedAt, &e.ResolvedAt, &e.LastNotifiedAt, &e.NotifyCount)
	if err != nil {
		return nil, nil // 无记录视为新建，不视为错误
	}
	return &e, nil
}

// ListOpenAlertEventsForRule 返回规则处于 pending/firing 状态的事件
// （模板绑定范围变化后，范围外悬挂事件的自动清理用）。
func (s *Store) ListOpenAlertEventsForRule(ctx context.Context, ruleID int64) ([]domain.AlertEvent, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, rule_id, device_id, series_key, state, value, started_at, resolved_at, last_notified_at, notify_count
		FROM alert_events WHERE rule_id=$1 AND state IN ('pending', 'firing')
	`, ruleID)
	if err != nil {
		return nil, fmt.Errorf("storage: list open alert events: %w", err)
	}
	defer rows.Close()
	var out []domain.AlertEvent
	for rows.Next() {
		var e domain.AlertEvent
		if err := rows.Scan(&e.ID, &e.RuleID, &e.DeviceID, &e.SeriesKey, &e.State,
			&e.Value, &e.StartedAt, &e.ResolvedAt, &e.LastNotifiedAt, &e.NotifyCount); err != nil {
			return nil, fmt.Errorf("storage: scan open alert events: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// GetAlertEventByID 返回单条告警事件（按事件主键）；不存在返回 ErrNotFound。
func (s *Store) GetAlertEventByID(ctx context.Context, id int64) (*domain.AlertEvent, error) {
	var e domain.AlertEvent
	err := s.pool.QueryRow(ctx, `
		SELECT id, rule_id, device_id, series_key, state, value, started_at, resolved_at, last_notified_at, notify_count
		FROM alert_events WHERE id=$1
	`, id).Scan(&e.ID, &e.RuleID, &e.DeviceID, &e.SeriesKey, &e.State,
		&e.Value, &e.StartedAt, &e.ResolvedAt, &e.LastNotifiedAt, &e.NotifyCount)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("storage: get alert event by id: %w", err)
	}
	return &e, nil
}

// ReportLog 报表发送记录。
type ReportLog struct {
	ID         int64     `json:"id"`
	TS         time.Time `json:"ts"`
	DeviceID   int64     `json:"device_id"`
	DeviceName string    `json:"device_name"`
	Window     string    `json:"window"`
	GraphCount int       `json:"graph_count"`
	Channels   string    `json:"channels"`
	SentCount  int       `json:"sent_count"`
	OK         bool      `json:"ok"`
	Error      string    `json:"error"`
}

// InsertReportLog 记录一次报表发送结果。
func (s *Store) InsertReportLog(ctx context.Context, l ReportLog) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO report_logs (device_id, device_name, time_window, graph_count, channels, sent_count, ok, error)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`, l.DeviceID, l.DeviceName, l.Window, l.GraphCount, l.Channels, l.SentCount, l.OK, l.Error)
	if err != nil {
		return fmt.Errorf("storage: insert report log: %w", err)
	}
	return nil
}

// ListReportLogs 返回最近的报表发送记录。
func (s *Store) ListReportLogs(ctx context.Context, limit int) ([]ReportLog, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, ts, COALESCE(device_id, 0), device_name, time_window, graph_count, channels, sent_count, ok, error
		FROM report_logs ORDER BY id DESC LIMIT $1
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("storage: list report logs: %w", err)
	}
	defer rows.Close()
	var out []ReportLog
	for rows.Next() {
		var l ReportLog
		if err := rows.Scan(&l.ID, &l.TS, &l.DeviceID, &l.DeviceName, &l.Window, &l.GraphCount, &l.Channels, &l.SentCount, &l.OK, &l.Error); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
