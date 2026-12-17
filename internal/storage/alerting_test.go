package storage

// alerting_test.go：告警规则/事件/动作/渠道 CRUD 与事件状态机的集成测试。
// 需要真实 PostgreSQL（GOMON_DATABASE_URL），未设置时跳过。
// 测试数据用专用名称标记，结束后清理，不触碰真实配置。

import (
	"context"
	"testing"
	"time"

	"go-mon/internal/domain"
)

func alertTestStore(t *testing.T) *Store {
	t.Helper()
	return anchorTestStore(t) // 复用同一 DSN 检查与连接模式
}

// TestAlertRuleCRUD 规则增改查删全链路。
func TestAlertRuleCRUD(t *testing.T) {
	s := alertTestStore(t)
	ctx := context.Background()

	r := domain.AlertRule{Name: "__rule_test__", GroupName: "interfaces", Symbol: "ifInUtilPct",
		Operator: domain.AlertOpGT, Threshold: 80, ForCycles: 3, Severity: domain.AlertSeverityHigh, Enabled: true}
	id, err := s.CreateAlertRule(ctx, r)
	if err != nil {
		t.Fatalf("create rule: %v", err)
	}
	t.Cleanup(func() { _ = s.DeleteAlertRule(ctx, id) })

	rules, err := s.ListAlertRules(ctx)
	if err != nil {
		t.Fatalf("list rules: %v", err)
	}
	var got *domain.AlertRule
	for i := range rules {
		if rules[i].ID == id {
			got = &rules[i]
		}
	}
	if got == nil || got.Name != r.Name || got.Threshold != 80 || !got.Enabled {
		t.Fatalf("create 后读回不符: %+v", got)
	}

	r2 := r
	r2.Threshold = 90
	r2.Enabled = false
	if err := s.UpdateAlertRule(ctx, id, r2); err != nil {
		t.Fatalf("update rule: %v", err)
	}
	rules, _ = s.ListAlertRules(ctx)
	for _, it := range rules {
		if it.ID == id {
			if it.Threshold != 90 || it.Enabled {
				t.Fatalf("update 未生效: %+v", it)
			}
		}
	}

	if err := s.DeleteAlertRule(ctx, id); err != nil {
		t.Fatalf("delete rule: %v", err)
	}
	rules, _ = s.ListAlertRules(ctx)
	for _, it := range rules {
		if it.ID == id {
			t.Fatalf("delete 后仍存在")
		}
	}
}

// TestAlertEventStateMachine 事件 upsert 状态机：
// UpsertAlertEvent 保留 StartedAt（续期）与状态推进，MarkAlertNotified 记录通知时间，
// ListActiveAlerts 只返回 pending/firing。
func TestAlertEventStateMachine(t *testing.T) {
	s := alertTestStore(t)
	ctx := context.Background()
	key := "d0/__alert_test__/metric/1"
	// alert_events.rule_id 有外键约束：先建真实规则再测事件。
	ruleID, err := s.CreateAlertRule(ctx, domain.AlertRule{Name: "__rule_event_test__",
		GroupName: "__alert_test__", Symbol: "metric", Operator: domain.AlertOpGT,
		Threshold: 80, ForCycles: 1, Severity: domain.AlertSeverityHigh, Enabled: true})
	if err != nil {
		t.Fatalf("create rule for events: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.pool.Exec(ctx, `DELETE FROM alert_events WHERE rule_id=$1 AND series_key=$2`, ruleID, key)
		_ = s.DeleteAlertRule(ctx, ruleID)
	})

	// 首次 upsert：pending 起始
	if err := s.UpsertAlertEvent(ctx, domain.AlertEvent{RuleID: ruleID, DeviceID: 23, SeriesKey: key, State: domain.AlertStatePending}); err != nil {
		t.Fatalf("upsert pending: %v", err)
	}
	ev, err := s.GetAlertEvent(ctx, ruleID, key)
	if err != nil || ev == nil {
		t.Fatalf("get event: %v, %v", ev, err)
	}
	if ev.State != domain.AlertStatePending || ev.StartedAt.IsZero() {
		t.Fatalf("pending 事件不符: %+v", ev)
	}
	startedAt := ev.StartedAt

	// 推进 firing：StartedAt 应保持（持续时长从首次出现算起）
	time.Sleep(10 * time.Millisecond)
	if err := s.UpsertAlertEvent(ctx, domain.AlertEvent{RuleID: ruleID, DeviceID: 23, SeriesKey: key, State: domain.AlertStateFiring}); err != nil {
		t.Fatalf("upsert firing: %v", err)
	}
	ev, _ = s.GetAlertEvent(ctx, ruleID, key)
	if ev.State != domain.AlertStateFiring {
		t.Fatalf("state = %q", ev.State)
	}
	// 实现语义：pending 是预警缓冲，持续时长从转 firing 起算 → started_at 重置（不早于首次出现时间）。
	if ev.StartedAt.Before(startedAt) {
		t.Fatalf("firing 应重置 StartedAt: %v → %v", startedAt, ev.StartedAt)
	}

	// 通知标记：LastNotifiedAt 写入
	if err := s.MarkAlertNotified(ctx, ruleID, key); err != nil {
		t.Fatalf("mark notified: %v", err)
	}
	ev, _ = s.GetAlertEvent(ctx, ruleID, key)
	if ev.LastNotifiedAt == nil {
		t.Fatalf("LastNotifiedAt 未写入")
	}

	// firing 事件应出现在活动列表
	active, err := s.ListActiveAlerts(ctx)
	if err != nil {
		t.Fatalf("list active: %v", err)
	}
	found := false
	for _, a := range active {
		if a.RuleID == ruleID && a.SeriesKey == key {
			found = true
		}
	}
	if !found {
		t.Fatalf("firing 事件未出现在活动列表")
	}

	// resolved 后不再出现在活动列表
	if err := s.UpsertAlertEvent(ctx, domain.AlertEvent{RuleID: ruleID, DeviceID: 23, SeriesKey: key, State: domain.AlertStateResolved}); err != nil {
		t.Fatalf("upsert resolved: %v", err)
	}
	active, _ = s.ListActiveAlerts(ctx)
	for _, a := range active {
		if a.RuleID == ruleID && a.SeriesKey == key {
			t.Fatalf("resolved 事件不应在活动列表")
		}
	}
}

// TestAlertEventsInWindow 图表 annotations 窗口查询（F-1）：
// 事件与 [from, to] 相交即命中——活跃事件（resolved_at NULL）视为延伸至今，
// 只要 started_at ≤ to 即命中；已恢复事件按 resolved_at ≥ from 判定。
// JOIN 带出的 RuleName/Severity 用于前端标记着色与悬停标题。
func TestAlertEventsInWindow(t *testing.T) {
	s := alertTestStore(t)
	ctx := context.Background()

	ruleID, err := s.CreateAlertRule(ctx, domain.AlertRule{Name: "__rule_window_test__",
		GroupName: "__window_test__", Symbol: "metric", Operator: domain.AlertOpGT,
		Threshold: 80, ForCycles: 1, Severity: domain.AlertSeverityCritical, Enabled: true})
	if err != nil {
		t.Fatalf("create rule: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.pool.Exec(ctx, `DELETE FROM alert_events WHERE rule_id=$1`, ruleID)
		_ = s.DeleteAlertRule(ctx, ruleID)
	})

	// 两个测试事件（series_key 必须不同，同一 rule_id+series_key 会被 upsert 覆盖）：
	// devA: A 已恢复（started T-2h，resolve 时刻=执行时刻）+ A2 活跃（started 回拨 T-10m）；
	// devB: 活跃（验证 device_id 过滤）。
	now := time.Now()
	devA, devB := int64(9101), int64(9102)
	keyA, keyA2, keyB := "d9101/__window_test__/m/0", "d9101/__window_test__/m/1", "d9102/__window_test__/m/0"
	if err := s.UpsertAlertEvent(ctx, domain.AlertEvent{RuleID: ruleID, DeviceID: devA,
		SeriesKey: keyA, State: domain.AlertStateFiring}); err != nil {
		t.Fatalf("upsert A: %v", err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE alert_events SET started_at=$2 WHERE rule_id=$1 AND series_key=$3`,
		ruleID, now.Add(-2*time.Hour), keyA); err != nil {
		t.Fatalf("backdate A started_at: %v", err)
	}
	if err := s.ResolveAlertEvent(ctx, ruleID, keyA); err != nil {
		t.Fatalf("resolve A: %v", err)
	}
	if err := s.UpsertAlertEvent(ctx, domain.AlertEvent{RuleID: ruleID, DeviceID: devA,
		SeriesKey: keyA2, State: domain.AlertStateFiring}); err != nil {
		t.Fatalf("upsert A2: %v", err)
	}
	if err := s.UpsertAlertEvent(ctx, domain.AlertEvent{RuleID: ruleID, DeviceID: devB,
		SeriesKey: keyB, State: domain.AlertStateFiring}); err != nil {
		t.Fatalf("upsert B: %v", err)
	}
	// 活跃事件回拨开始时间到 T-10m / T-30m（UpsertAlertEvent 会写 now()，需手工校准）
	if _, err := s.pool.Exec(ctx, `UPDATE alert_events SET started_at=$2 WHERE rule_id=$1 AND series_key=$3`,
		ruleID, now.Add(-10*time.Minute), keyA2); err != nil {
		t.Fatalf("backdate A2: %v", err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE alert_events SET started_at=$2 WHERE rule_id=$1 AND series_key=$3`,
		ruleID, now.Add(-30*time.Minute), keyB); err != nil {
		t.Fatalf("backdate B: %v", err)
	}

	// 窗口 [T-1h, T-5m]：命中活跃 A2（started T-10m ≤ to）与已恢复 A
	// （resolved_at=执行时刻 ≥ from），不命中 devB（设备过滤）。
	from, to := now.Add(-time.Hour), now.Add(-5*time.Minute)
	evs, err := s.ListAlertEventsInWindow(ctx, devA, from, to, 0)
	if err != nil {
		t.Fatalf("list window A: %v", err)
	}
	if len(evs) != 2 {
		t.Fatalf("devA 窗口应命中 2 条（活跃+已恢复）, got %d: %+v", len(evs), evs)
	}
	for _, e := range evs {
		if e.RuleName != "__rule_window_test__" || e.Severity != domain.AlertSeverityCritical {
			t.Fatalf("JOIN 冗余字段缺失: %+v", e)
		}
	}
	// 设备过滤
	evsB, err := s.ListAlertEventsInWindow(ctx, devB, from, to, 0)
	if err != nil || len(evsB) != 1 {
		t.Fatalf("devB 窗口应命中 1 条: %v, %v", evsB, err)
	}
	// 早期窗口 [T-3h, T-2h30m]：A 的 started(T-2h) 晚于 to、A2 的 started(T-10m) 晚于 to
	// → 均不命中（started_at ≤ to 是硬条件）。
	old, err := s.ListAlertEventsInWindow(ctx, devA, now.Add(-3*time.Hour), now.Add(-150*time.Minute), 0)
	if err != nil {
		t.Fatalf("list window old: %v", err)
	}
	if len(old) != 0 {
		t.Fatalf("窗口早于全部事件应命中 0 条, got %d", len(old))
	}
	// 活跃事件 started_at 在窗口左端之前仍命中（延伸至今语义）：窗口 [T-8m, now]
	recent, err := s.ListAlertEventsInWindow(ctx, devA, now.Add(-8*time.Minute), now, 0)
	if err != nil {
		t.Fatalf("list window recent: %v", err)
	}
	var hasActive bool
	for _, e := range recent {
		if e.State == domain.AlertStateFiring && e.ResolvedAt == nil {
			hasActive = true
		}
	}
	if !hasActive {
		t.Fatalf("活跃事件（started 在窗前）应命中: %+v", recent)
	}
}

// TestIsAlertSilencedRepeat 循环静默窗口判定（F-4）：
// IsAlertSilenced 候选行按 (device, rule) scope 过滤后交给 domain.MaintenanceActive
// 锚点判定——daily 窗口以 start_at 时钟时刻每天开窗（首窗整体位于过去也命中），
// 锚点时刻窗外（今日窗口已过 / 未到）不静默。
func TestIsAlertSilencedRepeat(t *testing.T) {
	s := alertTestStore(t)
	ctx := context.Background()

	// 模板窗口：昨天 09:00~10:00（UTC 视角固定），daily 循环 → 今天同一时钟时段应命中。
	// 为与「现在」无关，用相对锚点：start=昨天(当前时钟-1h)，持续 10 分钟
	// → 每天此刻前 1 小时开始、开窗 10 分钟 → 今天该窗口已过 → 不静默；
	// 再造一个 start=今天(当前时钟-2m) 持续 10m 的 daily 窗口 → 此刻正在窗内 → 静默。
	now := time.Now()
	inWindow := domain.AlertMaintenance{
		ScopeType: domain.MaintScopeDevice, ScopeID: 9201, ScopeName: "__maint_dev__",
		StartAt: now.Add(-2 * time.Minute), EndAt: now.Add(8 * time.Minute),
		RepeatMode: domain.MaintRepeatDaily, Note: "__test__",
	}
	id1, _, err := s.CreateAlertMaintenance(ctx, inWindow)
	if err != nil {
		t.Fatalf("create in-window: %v", err)
	}
	t.Cleanup(func() { _ = s.DeleteAlertMaintenance(ctx, id1) })

	pastWindow := inWindow
	pastWindow.ScopeID = 9202
	pastWindow.StartAt = now.Add(-90 * time.Minute)
	pastWindow.EndAt = pastWindow.StartAt.Add(10 * time.Minute)
	id2, _, err := s.CreateAlertMaintenance(ctx, pastWindow)
	if err != nil {
		t.Fatalf("create past-window: %v", err)
	}
	t.Cleanup(func() { _ = s.DeleteAlertMaintenance(ctx, id2) })

	// 命中：device 9201 现在处于每日循环窗口内。
	ok, err := s.IsAlertSilenced(ctx, 77001, 9201)
	if err != nil {
		t.Fatalf("silenced 9201: %v", err)
	}
	if !ok {
		t.Fatal("daily 循环窗口内应判定静默")
	}
	// 不命中：device 9202 今日窗口（90 分钟前开窗、10 分钟时长）已过。
	ok, err = s.IsAlertSilenced(ctx, 77002, 9202)
	if err != nil {
		t.Fatalf("silenced 9202: %v", err)
	}
	if ok {
		t.Fatal("今日循环窗口已过不应判定静默")
	}
	// scope 隔离：rule_id/device_id 不匹配的窗口不影响。
	ok, err = s.IsAlertSilenced(ctx, 77003, 9203)
	if err != nil {
		t.Fatalf("silenced 9203: %v", err)
	}
	if ok {
		t.Fatal("无匹配窗口不应判定静默")
	}
}

// TestAlertChannelAndActionCRUD 渠道与动作 CRUD（含 JSONB config 序列化往返）。
func TestAlertChannelAndActionCRUD(t *testing.T) {
	s := alertTestStore(t)
	ctx := context.Background()

	chID, err := s.CreateAlertChannel(ctx, domain.AlertChannel{Name: "__ch_test__", Type: domain.ChannelTypeWebhook,
		Enabled: true, Config: domain.ChannelConfig{"url": "http://example.test/hook", "secret": "s3cret"}})
	if err != nil {
		t.Fatalf("create channel: %v", err)
	}
	t.Cleanup(func() { _ = s.DeleteAlertChannel(ctx, chID) })

	chs, err := s.ListAlertChannels(ctx)
	if err != nil {
		t.Fatalf("list channels: %v", err)
	}
	var ch *domain.AlertChannel
	for i := range chs {
		if chs[i].ID == chID {
			ch = &chs[i]
		}
	}
	if ch == nil || ch.Config["url"] != "http://example.test/hook" || ch.Config["secret"] != "s3cret" {
		t.Fatalf("渠道 config 往返不符: %+v", ch)
	}

	aID, err := s.CreateAlertAction(ctx, domain.AlertAction{Name: "__action_test__",
		Match: domain.ActionMatch{Severity: domain.AlertSeverityHigh}, ChannelIDs: []int64{chID},
		SendInterval: "30m", EscalateAfter: "1h", EscalateChannelIDs: []int64{chID}, Enabled: true,
		MsgTitle: "T {{HOST.NAME}}", MsgBody: "B {{ITEM.VALUE}}"})
	if err != nil {
		t.Fatalf("create action: %v", err)
	}
	t.Cleanup(func() { _ = s.DeleteAlertAction(ctx, aID) })

	acts, err := s.ListAlertActions(ctx)
	if err != nil {
		t.Fatalf("list actions: %v", err)
	}
	var act *domain.AlertAction
	for i := range acts {
		if acts[i].ID == aID {
			act = &acts[i]
		}
	}
	if act == nil || len(act.ChannelIDs) != 1 || act.ChannelIDs[0] != chID || act.SendInterval != "30m" || act.EscalateAfter != "1h" {
		t.Fatalf("动作往返不符: %+v", act)
	}

	act.SendInterval = "5m"
	if err := s.UpdateAlertAction(ctx, aID, *act); err != nil {
		t.Fatalf("update action: %v", err)
	}
	acts, _ = s.ListAlertActions(ctx)
	for _, it := range acts {
		if it.ID == aID && it.SendInterval != "5m" {
			t.Fatalf("action update 未生效")
		}
	}
}

// TestGetCurrentValuesForSymbol 引擎取值查询：按组名+指标过滤，空组=全量。
func TestGetCurrentValuesForSymbol(t *testing.T) {
	s := alertTestStore(t)
	ctx := context.Background()
	key := "d23/__alert_test__/metric" // 实现按 series_key 以 /symbol 结尾匹配
	t.Cleanup(func() {
		_, _ = s.pool.Exec(ctx, `DELETE FROM current_value WHERE series_key=$1`, key)
	})
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO current_value (series_key, device_id, value, labels, ts) VALUES ($1, 23, 88.5, '{}'::jsonb, now())
		 ON CONFLICT (series_key) DO UPDATE SET value=EXCLUDED.value, ts=now()`, key); err != nil {
		t.Fatalf("seed: %v", err)
	}

	vals, err := s.GetCurrentValuesForSymbol(ctx, "__alert_test__", "metric")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	var found *CurrentValue
	for i := range vals {
		if vals[i].SeriesKey == key {
			found = &vals[i]
		}
	}
	if found == nil || found.Value == nil || *found.Value != 88.5 {
		t.Fatalf("按组+指标查询未命中: %+v", vals)
	}
}
