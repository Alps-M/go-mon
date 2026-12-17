// Package alerting 实现告警引擎：周期评估告警规则对实时值的阈值条件，
// 维护 pending → firing → resolved 状态机，状态转换时按动作路由到渠道发送通知。
package alerting

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"go-mon/internal/domain"
	"go-mon/internal/storage"
	"go-mon/internal/template"
	"go-mon/internal/triggerexpr"
	"go-mon/internal/tsdb"
)

// Engine 是告警评估引擎。
type Engine struct {
	store    *storage.Store
	tsdb     *tsdb.Store // 告警图表数据源（邮件附图）
	logger   *slog.Logger
	interval time.Duration
	baseURL  string // 对外访问地址（构造告警图表链接 {{EVENT.GRAPHURL}}），空=不带链接

	// 通知抗风暴配置（SetNotifyOptions 注入；默认值见 NewEngine）：
	notifyWorkers  int           // 通知发送 worker 数（G-4：渠道发送从裸 goroutine 收敛为固定池）
	groupThreshold int           // 单轮单渠道 problem 通知达到该条数即聚合为摘要（0=禁用聚合）
	flapWindow     time.Duration // 抖动抑制窗口：resolved 后该时长内再次 firing 不发通知（0=禁用）

	mu              sync.Mutex
	notifyQ         chan notifyJob       // 通知发送队列（Run 启动时创建；未启动时 nil=同步发送，单测兼容）
	notifyBatch     []notifyItem         // 当前评估轮收集的待发通知（轮末 flushNotifyBatch 统一发送/聚合）
	counters        map[string]int       // "ruleID:seriesKey" → 连续满足次数
	macros          map[string]string    // 全局宏（每轮刷新，触发器表达式 {$X} 展开用）
	deviceGroups    map[int64]string     // deviceID → 设备组名（每轮刷新，条件匹配用）
	deviceTemplates map[int64][]int64    // deviceID → 绑定的模板 ID 列表（每轮刷新，模板触发器求值范围用）
	unitCache       map[int64]tplUnits   // templateID → YAML + 单位映射记忆化（YAML 未变更不重复解析）
	metricUnits     map[string]string    // "采集组/指标" → 模板卡片单位（每轮刷新，邮件当前值/阈值带单位）
	opRuns          map[string]time.Time // 延迟操作步骤执行记忆（key 规则:实例:动作:步骤；重启丢失，仅影响升级记忆）
	resolvedAt      map[string]time.Time // seriesKey → 最近一次 resolved 时刻（抖动抑制判定；重启丢失仅影响首轮抑制）
	closed          map[string]bool      // 手动关闭的事件（条件为 FALSE 前保持关闭，防关闭后立刻复活）
	depMap          map[int64][]int64    // ruleID → 上游规则 ID 列表（每轮刷新，依赖抑制判定用）
	depFiring       map[int64]bool       // ruleID → 本轮已判定的「上游存在 firing」结果（轮内 memo，避免重复查库）
	// 动作与渠道缓存（每轮评估前刷新，避免每次规则命中都查库）。
	actions  []domain.AlertAction
	channels map[int64]domain.AlertChannel
}

// notifyJob 是一条待执行的发送任务（捕获渠道与渲染后的 payload，worker 内执行）。
type notifyJob func(context.Context)

// notifyItem 是评估轮内收集的单条待发通知（sendToChannels 渲染后的产物）。
type notifyItem struct {
	ch      domain.AlertChannel
	payload domain.AlertPayload // MessageTitle/MessageBody 已按渠道渲染完毕
}

// notifyQSize 是通知发送队列容量：满时丢弃并记 ERROR（对齐 Zabbix 缓冲有界，
// 宁丢通知不拖垮评估循环）。
const notifyQSize = 512

// ErrManualCloseNotAllowed 表示该触发器未启用手动关闭（Zabbix Allow manual close 未勾选）。
var ErrManualCloseNotAllowed = errors.New("alerting: manual close not allowed for this trigger")

// NewEngine 构造告警引擎。baseURL 为对外访问地址（如 https://mon.example.com），
// 用于告警消息中的图表链接；空串表示不带链接。tsdb 用于取触发指标前后数据画图。
// 通知抗风暴参数取默认值（16 worker / 聚合阈值 3 / 抖动窗口 5m），可用
// SetNotifyOptions 覆盖。
func NewEngine(store *storage.Store, interval time.Duration, baseURL string, tsdbStore *tsdb.Store, logger *slog.Logger) *Engine {
	if logger == nil {
		logger = slog.Default()
	}
	return &Engine{
		store:           store,
		tsdb:            tsdbStore,
		logger:          logger,
		interval:        interval,
		baseURL:         baseURL,
		notifyWorkers:   16,
		groupThreshold:  3,
		flapWindow:      5 * time.Minute,
		counters:        map[string]int{},
		macros:          map[string]string{},
		opRuns:          map[string]time.Time{},
		resolvedAt:      map[string]time.Time{},
		closed:          map[string]bool{},
		depMap:          map[int64][]int64{},
		depFiring:       map[int64]bool{},
		deviceGroups:    map[int64]string{},
		deviceTemplates: map[int64][]int64{},
		channels:        map[int64]domain.AlertChannel{},
	}
}

// SetBaseURL 更新对外访问地址（配置在线变更时同步）。
func (e *Engine) SetBaseURL(u string) {
	e.baseURL = u
}

// SetNotifyOptions 更新通知抗风暴参数（配置在线变更时同步）：
// workers=发送 worker 数（<1 回退 1）；groupThreshold=单轮单渠道聚合阈值（0=禁用）；
// flapWindowSec=抖动抑制窗口秒数（0=禁用）。
func (e *Engine) SetNotifyOptions(workers, groupThreshold, flapWindowSec int) {
	if workers < 1 {
		workers = 1
	}
	e.mu.Lock()
	e.notifyWorkers = workers
	e.groupThreshold = groupThreshold
	e.flapWindow = time.Duration(flapWindowSec) * time.Second
	e.mu.Unlock()
}

// Run 阻塞运行评估循环直到 ctx 取消。启动时创建通知 worker 池（G-4：固定
// worker 数发送，防止大规模告警时无界 goroutine 风暴），退出时排空队列。
func (e *Engine) Run(ctx context.Context) {
	e.mu.Lock()
	workers := e.notifyWorkers
	e.mu.Unlock()
	q := make(chan notifyJob, notifyQSize)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range q {
				job(ctx)
			}
		}()
	}
	e.mu.Lock()
	e.notifyQ = q
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.notifyQ = nil
		e.mu.Unlock()
		close(q) // 排空已入队通知后 worker 退出
		wg.Wait()
	}()

	ticker := time.NewTicker(e.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := e.evaluate(ctx); err != nil {
				e.logger.Warn("alerting: evaluate failed", "err", err)
			}
		}
	}
}

// submitNotify 提交一条发送任务到 worker 池；队列满则丢弃并记 ERROR
// （抗风暴语义：通知可有界丢失，评估循环不可阻塞）。worker 未启动
// （单测直接调用路径）时同步执行。
func (e *Engine) submitNotify(ctx context.Context, job notifyJob) {
	e.mu.Lock()
	q := e.notifyQ
	e.mu.Unlock()
	if q == nil {
		job(ctx)
		return
	}
	select {
	case q <- job:
	default:
		e.logger.Error("alerting: notify queue full, dropping notification")
	}
}

// evaluate 执行一轮规则评估：先刷新动作/渠道/宏/设备组缓存，再逐规则评估。
func (e *Engine) evaluate(ctx context.Context) error {
	// 刷新动作与渠道缓存（本轮所有规则命中时共用）。
	actions, err := e.store.ListAlertActions(ctx)
	if err != nil {
		return fmt.Errorf("list actions: %w", err)
	}
	chs, err := e.store.ListAlertChannels(ctx)
	if err != nil {
		return fmt.Errorf("list channels: %w", err)
	}
	macros, err := e.store.GlobalMacrosMap(ctx)
	if err != nil {
		return fmt.Errorf("list global macros: %w", err)
	}
	devices, err := e.store.ListDevices(ctx)
	if err != nil {
		return fmt.Errorf("list devices: %w", err)
	}
	groups := map[int64]string{}
	templates := map[int64][]int64{}
	for _, d := range devices {
		groups[d.ID] = d.GroupName
		if len(d.TemplateIDs) > 0 {
			tids := make([]int64, len(d.TemplateIDs))
			copy(tids, d.TemplateIDs)
			templates[d.ID] = tids
		}
	}
	e.mu.Lock()
	e.actions = actions
	e.channels = map[int64]domain.AlertChannel{}
	for _, c := range chs {
		e.channels[c.ID] = c
	}
	e.macros = macros
	e.deviceGroups = groups
	e.mu.Unlock()

	e.mu.Lock()
	e.deviceTemplates = templates
	e.mu.Unlock()

	// 依赖抑制（Zabbix trigger dependency）：每轮刷新依赖图并清空轮内判定 memo。
	depMap, err := e.store.ListAlertRuleDeps(ctx)
	if err != nil {
		return fmt.Errorf("list alert rule deps: %w", err)
	}
	e.mu.Lock()
	e.depMap = depMap
	e.depFiring = map[int64]bool{}
	e.mu.Unlock()

	rules, err := e.store.ListAlertRules(ctx)
	if err != nil {
		return fmt.Errorf("list rules: %w", err)
	}
	// 手动关闭标记随规则删除联动收缩（整改 C-3 部分）：closed map 原本只增不减，
	// 已删除规则的标记长驻内存；每轮评估按现存规则 ID 集收缩一次。
	e.pruneClosed(rules)
	// 模板单位映射（邮件「当前值/阈值」带单位展示，跟随模板卡片定义的单位）。
	e.refreshMetricUnits(ctx, rules)
	// 全局范围清扫（对齐 Zabbix：触发器禁用/主机解绑后不保留未决问题）：
	//   - 禁用的触发器：其 pending/firing 事件全部自动恢复（不发恢复通知）；
	//   - 启用的模板触发器：只对绑定模板的设备求值，范围外事件自动恢复。
	// 设备删除（缓存里不再有该设备）同样落入"范围外"分支被清理。
	for _, rule := range rules {
		switch {
		case !rule.Enabled:
			// 禁用即全范围清空——该规则不保留任何未决事件
			e.resolveOutOfScopeEvents(ctx, rule.ID, map[int64]bool{})
		case rule.TemplateID != nil && *rule.TemplateID > 0:
			e.resolveOutOfScopeEvents(ctx, rule.ID, e.templateDeviceSet(*rule.TemplateID))
		default:
			// 悬空规则（template_id 为空，模板删除残留，外键为 SET NULL）：
			// 停用评估并清空未决事件；启动清理会将其删除，此处兜底防运行期
			// 残留继续以跨设备语义持续告警。
			e.resolveOutOfScopeEvents(ctx, rule.ID, map[int64]bool{})
		}
	}
	for _, rule := range rules {
		if !rule.Enabled {
			continue
		}
		if rule.TemplateID == nil || *rule.TemplateID <= 0 {
			continue // 悬空规则不评估（触发器必须归属模板，见启动清理）
		}
		if err := e.evaluateRule(ctx, rule); err != nil {
			e.logger.Warn("alerting: rule evaluation failed", "rule", rule.Name, "err", err)
		}
	}

	// firing 状态事件的重发抑制/升级检查（send_interval / escalate_after）。
	if err := e.checkRepeatAndEscalate(ctx); err != nil {
		e.logger.Warn("alerting: repeat/escalate check failed", "err", err)
	}
	// 轮末统一发送本批收集的通知（风暴聚合：单渠道 problem 达阈值合并为摘要）。
	e.flushNotifyBatch(ctx)
	return nil
}

// tplUnits 是模板单位映射的记忆化条目：YAML 未变更时直接复用已解析结果。
type tplUnits struct {
	yaml  string
	units map[string]string
}

// refreshMetricUnits 刷新「采集组/指标 → 模板单位」映射：仅解析规则引用的模板，
// 按 YAML 内容记忆化（每轮只查库不重复解析；模板删除后不再贡献单位）。
func (e *Engine) refreshMetricUnits(ctx context.Context, rules []domain.AlertRule) {
	tids := map[int64]bool{}
	for _, r := range rules {
		if r.TemplateID != nil && *r.TemplateID > 0 {
			tids[*r.TemplateID] = true
		}
	}
	loaded := map[int64]string{}
	for id := range tids {
		tpl, err := e.store.GetTemplate(ctx, id)
		if err != nil || tpl.Yaml == "" {
			continue
		}
		loaded[id] = tpl.Yaml
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.unitCache == nil {
		e.unitCache = map[int64]tplUnits{}
	}
	merged := map[string]string{}
	for id, y := range loaded {
		cached, ok := e.unitCache[id]
		if !ok || cached.yaml != y {
			cached = tplUnits{yaml: y, units: template.UnitMap(y)}
			e.unitCache[id] = cached
		}
		for k, v := range cached.units {
			if _, dup := merged[k]; !dup {
				merged[k] = v
			}
		}
	}
	e.metricUnits = merged
}

// unitFor 触发指标在模板卡片中的展示单位（"采集组/指标" 键；未定义返回空）。
func (e *Engine) unitFor(group, symbol string) string {
	if group == "" || symbol == "" {
		return ""
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.metricUnits[group+"/"+symbol]
}

// pruneClosed 清理已删除规则的手动关闭标记（key 格式 "<ruleID>:<seriesKey>"）。
func (e *Engine) pruneClosed(rules []domain.AlertRule) {
	live := make(map[int64]bool, len(rules))
	for _, r := range rules {
		live[r.ID] = true
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for k := range e.closed {
		id, _, ok := strings.Cut(k, ":")
		rid, err := strconv.ParseInt(id, 10, 64)
		if !ok || err != nil || !live[rid] {
			delete(e.closed, k)
		}
	}
}

// evaluateRule 评估单条规则。
// 表达式模式（rule.Expr 非空）：按实例分组取全部 symbol 值，评估多指标表达式。
// 简单阈值模式（兼容）：operator + threshold 单值判断。
func (e *Engine) evaluateRule(ctx context.Context, rule domain.AlertRule) error {
	if strings.TrimSpace(rule.Expr) != "" {
		return e.evaluateRuleExpr(ctx, rule)
	}
	values, err := e.store.GetCurrentValuesForSymbol(ctx, rule.GroupName, rule.Symbol)
	if err != nil {
		return fmt.Errorf("get values: %w", err)
	}

	// 模板绑定语义（与表达式模式一致）：模板规则只评估绑定了该模板的设备；
	// 范围外事件清理由每轮起步的全局清扫负责。
	if tid := rule.TemplateID; tid != nil && *tid > 0 {
		bound := e.templateDeviceSet(*tid)
		scoped := make([]storage.CurrentValue, 0, len(values))
		for _, cv := range values {
			if bound[cv.DeviceID] {
				scoped = append(scoped, cv)
			}
		}
		values = scoped
		if len(values) == 0 {
			return nil
		}
	}

	forCycles := e.effectiveForCycles(rule)
	for _, cv := range values {
		if cv.Value == nil {
			continue
		}
		key := fmt.Sprintf("%d:%s", rule.ID, cv.SeriesKey)
		satisfied := checkCondition(rule.Operator, rule.Threshold, *cv.Value)
		e.mu.Lock()
		count := e.counters[key]
		if satisfied {
			e.counters[key] = count + 1
		} else {
			delete(e.counters, key)
		}
		e.mu.Unlock()

		state := classifyState(satisfied, count+1, forCycles)
		if err := e.transition(ctx, rule, cv, state); err != nil {
			e.logger.Warn("alerting: transition failed", "series", cv.SeriesKey, "err", err)
		}
	}
	return nil
}

// effectiveForCycles 计算规则的触发周期数：ForDuration（秒）优先换算为评估轮数，
// 否则用 ForCycles。换算向上取整且至少为 1。
func (e *Engine) effectiveForCycles(rule domain.AlertRule) int {
	if rule.ForDuration <= 0 {
		if rule.ForCycles < 1 {
			return 1
		}
		return rule.ForCycles
	}
	cycles := (rule.ForDuration + int(e.interval) - 1) / int(e.interval)
	if cycles < 1 {
		cycles = 1
	}
	return cycles
}

// evaluateRuleExpr 表达式模式：按 设备×实例 分桶，逐桶解析引用并求值。
// 语义对齐 Zabbix trigger：
//   - 问题表达式评估 TRUE → 问题（for_duration 计时冲触发）
//   - 恢复模式 RecoveryMode（Zabbix OK event generation）：
//     expression          条件不满足即恢复（默认）
//     recovery_expression 问题表达式 FALSE 且恢复表达式 TRUE 才恢复（滞后区）
//     none                永不自动恢复，只等待手动关闭
//   - 手动关闭后需先观察到条件为 FALSE 才重新武装，避免关了又立刻复活
//   - 表达式结果未知（全部引用无数据）时本轮状态不变
func (e *Engine) evaluateRuleExpr(ctx context.Context, rule domain.AlertRule) error {
	// 全局宏在每轮评估时展开（如阈值 {$IF_UTIL_CRIT}；宏可注入函数参数）。
	e.mu.Lock()
	macros := e.macros
	e.mu.Unlock()
	problemStr := expandGlobalMacros(rule.Expr, macros)
	pRefs, pRewritten, err := triggerexpr.Analyze(problemStr)
	if err != nil {
		return fmt.Errorf("analyze problem expr: %w", err)
	}
	mode := rule.RecoveryMode
	if strings.TrimSpace(mode) == "" {
		mode = domain.RecoveryModeExpression
	}
	// 兼容防御：早于 0024 的行 recovery_expr 有值但模式缺失时按滞后区处理。
	if strings.TrimSpace(rule.RecoveryExpr) != "" && mode == domain.RecoveryModeExpression {
		mode = domain.RecoveryModeRecoveryExpression
	}
	var rRefs []triggerexpr.Ref
	rRewritten := ""
	if mode == domain.RecoveryModeRecoveryExpression && strings.TrimSpace(rule.RecoveryExpr) != "" {
		rRefs, rRewritten, err = triggerexpr.Analyze(expandGlobalMacros(rule.RecoveryExpr, macros))
		if err != nil {
			return fmt.Errorf("analyze recovery expr: %w", err)
		}
	}

	// 抓取全部被引用采集组的实时值（跨组表达式一次覆盖；组级兜底 rule.GroupName）。
	groups := triggerexpr.Groups(pRefs)
	rGroups := triggerexpr.Groups(rRefs)
	for _, g := range rGroups {
		if g != "" && !containsString(groups, g) {
			groups = append(groups, g)
		}
	}
	if len(groups) == 0 {
		groups = []string{rule.GroupName}
	}
	merged := []storage.CurrentValue{}
	for _, g := range groups {
		if g == "" {
			continue
		}
		values, err := e.store.GetCurrentValuesForSymbol(ctx, g, "")
		if err != nil {
			return fmt.Errorf("get values for expr %q: %w", g, err)
		}
		merged = append(merged, values...)
	}

	// Zabbix 绑定语义：模板触发器只对绑定了该模板的设备求值——其他设备即使
	// 采集了同组指标也不评估。范围外事件的自动清理由每轮 ticks 起步的全局清扫
	// （resolveOpenEvents）负责，这里只做求值范围过滤。
	if tid := rule.TemplateID; tid != nil && *tid > 0 {
		bound := e.templateDeviceSet(*tid)
		scoped := make([]storage.CurrentValue, 0, len(merged))
		for _, cv := range merged {
			if bound[cv.DeviceID] {
				scoped = append(scoped, cv)
			}
		}
		merged = scoped
		if len(merged) == 0 {
			return nil
		}
	}

	// 设备×实例分桶（对齐 Zabbix：表达式按 host+item 上下文求值；
	// 不同设备同实例名不得互相污染）。
	type bucketKey struct {
		dev  int64
		inst string
	}
	buckets := map[bucketKey][]storage.CurrentValue{}
	for _, cv := range merged {
		inst := seriesInstance(cv.SeriesKey)
		buckets[bucketKey{cv.DeviceID, inst}] = append(buckets[bucketKey{cv.DeviceID, inst}], cv)
	}

	forCycles := e.effectiveForCycles(rule)
	for bk, cvs := range buckets {
		e.evalInstanceExpr(ctx, rule, mode, bk.dev, bk.inst, cvs,
			pRefs, pRewritten, rRefs, rRewritten, forCycles)
	}
	return nil
}

// containsString 判断切片是否包含该值。
func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// templateDeviceSet 返回绑定了该模板的设备集合（对齐 Zabbix 模板链接语义：
// 模板触发器只对链接该模板的主机求值）。随每轮设备缓存刷新。
func (e *Engine) templateDeviceSet(templateID int64) map[int64]bool {
	bound := map[int64]bool{}
	e.mu.Lock()
	for dev, tids := range e.deviceTemplates {
		for _, t := range tids {
			if t == templateID {
				bound[dev] = true
				break
			}
		}
	}
	e.mu.Unlock()
	return bound
}

// resolveOutOfScopeEvents 清理求值范围外的悬挂事件：设备解绑模板 / 绑定变更 /
// 设备删除后，这些事件不再可达（评估永远跳过，永远不会自然走到恢复逻辑），
// 统一自动恢复落库。与正常恢复不同：不发送恢复通知（设备可能刚被解绑，
// 给它发恢复邮件只会造成困惑），只改状态并清内存计数器，日志可查。
func (e *Engine) resolveOutOfScopeEvents(ctx context.Context, ruleID int64, bound map[int64]bool) {
	events, err := e.store.ListOpenAlertEventsForRule(ctx, ruleID)
	if err != nil {
		e.logger.Warn("alerting: list open events for scope sweep failed", "rule", ruleID, "err", err)
		return
	}
	for _, ev := range events {
		if bound[ev.DeviceID] {
			continue
		}
		e.mu.Lock()
		delete(e.counters, fmt.Sprintf("%d:%s", ruleID, ev.SeriesKey))
		e.mu.Unlock()
		if err := e.store.ResolveAlertEvent(ctx, ruleID, ev.SeriesKey); err != nil {
			if !errors.Is(err, storage.ErrNotFound) {
				e.logger.Warn("alerting: out-of-scope event resolve failed", "rule", ruleID, "series", ev.SeriesKey, "err", err)
			}
			continue
		}
		e.logger.Info("alerting: out-of-scope alert event auto-resolved (device not bound to template)", "rule", ruleID, "series", ev.SeriesKey, "device", ev.DeviceID)
	}
}

// seriesInstance 提取 series 的实例段（4 段以上取首个实例名之后的全量文本；
// 组级 series（无实例）返回空串）。d{id}/{group}/{symbol}/{instance}。
func seriesInstance(seriesKey string) string {
	parts := strings.SplitN(seriesKey, "/", 4)
	if len(parts) < 4 {
		return ""
	}
	return parts[3]
}

// seriesGroupSymbol 从 series key（d{device}/{group}/{symbol}[/{instance}]）提取采集组与指标名。
// 标量指标无 instance 段（三段）同样适用。
func seriesGroupSymbol(seriesKey string) (group, symbol string) {
	parts := strings.Split(seriesKey, "/")
	if len(parts) < 3 || !strings.HasPrefix(parts[0], "d") {
		return "", ""
	}
	return parts[1], parts[2]
}

// seriesKeyOf 选出实例内的基准 series（rule 主指标优先），用于事件状态 key。
func seriesKeyOf(_ int64, rule domain.AlertRule, cvs []storage.CurrentValue) string {
	pick := ""
	for _, cv := range cvs {
		g, s := func() (string, string) {
			parts := strings.SplitN(cv.SeriesKey, "/", 4)
			if len(parts) < 3 {
				return "", ""
			}
			return parts[1], parts[2]
		}()
		if s == rule.Symbol && (rule.GroupName == "" || g == rule.GroupName) {
			return cv.SeriesKey // 主指标命中
		}
		if pick == "" {
			pick = cv.SeriesKey
		}
	}
	return pick
}

// evalInstanceExpr 评估单个 设备×实例 上下文（表达式模式主循环中的一桶）。
func (e *Engine) evalInstanceExpr(ctx context.Context, rule domain.AlertRule, mode string,
	deviceID int64, instance string, cvs []storage.CurrentValue,
	pRefs []triggerexpr.Ref, pRewritten string, rRefs []triggerexpr.Ref, rRewritten string, forCycles int) {

	res := newRoundResolver(e, ctx, deviceID, instance, cvs)
	sat, _, satKnown, err := resolveAndEval(pRefs, pRewritten, res)
	if err != nil {
		e.logger.Warn("alerting: trigger expr eval failed", "rule", rule.Name, "err", err)
		return
	}
	if !satKnown {
		// 全部引用无数据 → 表达式结果 unknown：保持原状态（Zabbix unknown 语义）。
		return
	}
	refKey := seriesKeyOf(deviceID, rule, cvs)
	refCV := findCVBySeries(cvs, refKey)
	stateKey := fmt.Sprintf("%d:%s", rule.ID, refKey)

	// 事件现状（决定滞留/恢复/手动关闭防复活）。读取失败按"无事件"保守决策，但必须留痕。
	existing, err := e.store.GetAlertEvent(ctx, rule.ID, refKey)
	if err != nil {
		e.logger.Warn("alerting: read previous event failed (treated as none)", "rule", rule.ID, "series", refKey, "err", err)
	}
	prev := ""
	if existing != nil {
		prev = existing.State
	}

	// 手动关闭后：条件仍 TRUE 时保持已关闭状态，直至观察到 FALSE 再重新武装。
	e.mu.Lock()
	manuallyClosed := e.closed[stateKey]
	e.mu.Unlock()
	if sat && manuallyClosed && prev == domain.AlertStateResolved {
		e.mu.Lock()
		delete(e.counters, stateKey)
		e.mu.Unlock()
		return
	}

	if !sat {
		// 条件为 FALSE 后解除手动关闭武装标记。
		e.mu.Lock()
		delete(e.closed, stateKey)
		e.mu.Unlock()

		switch mode {
		case domain.RecoveryModeNone:
			if prev == domain.AlertStateFiring {
				// none 模式：永不自动恢复（对齐 Zabbix "None"），等待手动关闭。
				return
			}
			// pending 阶段条件失效：静默清理（还没发过问题通知）。
		case domain.RecoveryModeRecoveryExpression:
			recovered, _, _, rerr := resolveAndEval(rRefs, rRewritten, res)
			if rerr != nil {
				e.logger.Warn("alerting: recovery expr eval failed", "rule", rule.Name, "err", rerr)
			}
			if rerr != nil || !recovered {
				if prev == domain.AlertStateFiring {
					// 问题表达式 FALSE 且恢复条件未成立（或评估出错）→ 滞后区滞留。
					return
				}
				// pending && 滞后区（或恢复表达式出错）→ 静默清理。
			}
		default: // expression：条件不满足即恢复
		}
	}

	e.mu.Lock()
	count := e.counters[stateKey]
	if sat {
		e.counters[stateKey] = count + 1
	} else {
		delete(e.counters, stateKey)
	}
	e.mu.Unlock()
	state := classifyState(sat, count+1, forCycles)
	if err := e.transitionWithPrev(ctx, rule, refCV, state, existing); err != nil {
		e.logger.Warn("alerting: transition failed", "series", refKey, "err", err)
	}
}

// findCVBySeries 在实例值列表中找指定 seriesKey 的 CurrentValue（找不到取首条）。
func findCVBySeries(cvs []storage.CurrentValue, seriesKey string) storage.CurrentValue {
	for _, cv := range cvs {
		if cv.SeriesKey == seriesKey {
			return cv
		}
	}
	if len(cvs) > 0 {
		return cvs[0]
	}
	return storage.CurrentValue{}
}

// expandGlobalMacros 展开字符串中的 {$NAME} 全局宏引用（触发器表达式评估前）。
// 未定义的宏引用保留原文（便于排查配置错误）。
func expandGlobalMacros(s string, macros map[string]string) string {
	if s == "" || len(macros) == 0 || !strings.Contains(s, "{$") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == '{' && i+1 < len(s) && s[i+1] == '$' {
			end := strings.IndexByte(s[i:], '}')
			if end > 2 {
				name := s[i+2 : i+end]
				if v, ok := macros[name]; ok {
					b.WriteString(v)
					i += end + 1
					continue
				}
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// checkCondition 判断值是否满足阈值条件。
func checkCondition(op string, threshold, value float64) bool {
	switch op {
	case domain.AlertOpGTE:
		return value >= threshold
	case domain.AlertOpGT:
		return value > threshold
	case domain.AlertOpLTE:
		return value <= threshold
	case domain.AlertOpLT:
		return value < threshold
	case domain.AlertOpEQ:
		return value == threshold
	case domain.AlertOpNEQ:
		return value != threshold
	default:
		return false
	}
}

// classifyState 根据满足情况与连续计数返回告警状态。
func classifyState(satisfied bool, consecutive, forCycles int) string {
	if !satisfied {
		return domain.AlertStateResolved
	}
	if consecutive >= forCycles {
		return domain.AlertStateFiring
	}
	return domain.AlertStatePending
}

// transition 处理状态转换：仅在状态变化时写 DB 和发通知。
func (e *Engine) transition(ctx context.Context, rule domain.AlertRule, cv storage.CurrentValue, newState string) error {
	// 查当前事件状态：仅状态实际变化时通知（pending→firing→resolved）。
	existing, err := e.store.GetAlertEvent(ctx, rule.ID, cv.SeriesKey)
	if err != nil {
		e.logger.Warn("alerting: read current event failed (treated as none)", "rule", rule.ID, "series", cv.SeriesKey, "err", err)
	}
	return e.transitionWithPrev(ctx, rule, cv, newState, existing)
}

// transitionWithPrev 带已知事件状态的转换（表达式路径每桶已查过一次，避免重复查询）。
func (e *Engine) transitionWithPrev(ctx context.Context, rule domain.AlertRule, cv storage.CurrentValue, newState string, existing *domain.AlertEvent) error {
	prevState := ""
	if existing != nil {
		prevState = existing.State
	}
	err := e.store.UpsertAlertEvent(ctx, domain.AlertEvent{
		RuleID:    rule.ID,
		DeviceID:  cv.DeviceID,
		SeriesKey: cv.SeriesKey,
		State:     newState,
		Value:     cv.Value,
	})
	if err != nil {
		return err
	}
	// resolved 时刻记账（抖动抑制判定依据）：重启丢失仅影响首轮抑制，可接受。
	if newState == domain.AlertStateResolved && newState != prevState {
		key := fmt.Sprintf("%d:%s", rule.ID, cv.SeriesKey)
		e.mu.Lock()
		e.resolvedAt[key] = time.Now()
		if len(e.resolvedAt) > 8192 { // 防泄漏：超限整体重置（同 opRuns 模式）
			e.resolvedAt = map[string]time.Time{}
		}
		e.mu.Unlock()
	}

	// 状态未变化不发（避免每轮重复通知；firing 重发由 checkRepeatAndEscalate 处理）。
	if newState == prevState {
		return nil
	}
	// pending 不通知；firing 与 resolved 通知。
	if newState == domain.AlertStateFiring || newState == domain.AlertStateResolved {
		e.dispatch(ctx, rule, cv, newState, existing)
		if err := e.store.MarkAlertNotified(ctx, rule.ID, cv.SeriesKey); err != nil {
			e.logger.Warn("alerting: mark notified failed", "err", err)
		}
	}
	return nil
}

// hasFiringDep 依赖抑制判定：本规则的上游触发器是否存在 firing 事件。
// 轮内 memo 化（同一规则多个 series 命中时只查一次库）。
func (e *Engine) hasFiringDep(ctx context.Context, ruleID int64) bool {
	e.mu.Lock()
	deps := e.depMap[ruleID]
	if v, ok := e.depFiring[ruleID]; ok {
		e.mu.Unlock()
		return v
	}
	e.mu.Unlock()
	if len(deps) == 0 {
		return false
	}
	firing, err := e.store.HasFiringEvents(ctx, deps)
	if err != nil {
		e.logger.Warn("alerting: dependency check failed (treated as no firing)", "rule_id", ruleID, "err", err)
		return false
	}
	e.mu.Lock()
	e.depFiring[ruleID] = firing
	e.mu.Unlock()
	return firing
}

// flapped 抖动抑制判定：series 在抖动窗口内发生过 resolved，再次 firing 属于
// 状态抖动（flapping），通知被抑制（事件照常记录）。
func (e *Engine) flapped(ruleID int64, seriesKey string, now time.Time) bool {
	if e.flapWindow <= 0 {
		return false
	}
	key := fmt.Sprintf("%d:%s", ruleID, seriesKey)
	e.mu.Lock()
	defer e.mu.Unlock()
	last, ok := e.resolvedAt[key]
	return ok && now.Sub(last) < e.flapWindow
}

// dispatch 按规则匹配事件源为 trigger 的动作，逐条件评估后执行各操作步骤。
// 老规则（无动作匹配或动作全禁用）回退到 webhook_url 兼容路径。
// 通知抑制优先级：静默窗口 > 触发器依赖 > 抖动窗口（事件均已先落库，仅抑制通知）。
func (e *Engine) dispatch(ctx context.Context, rule domain.AlertRule, cv storage.CurrentValue, state string, existing *domain.AlertEvent) {
	// 静默窗口检查（Zabbix maintenance 语义）：事件已先落库，这里只抑制通知。
	if sil, err := e.store.IsAlertSilenced(ctx, rule.ID, cv.DeviceID); err == nil && sil {
		e.logger.Info("alerting: notification suppressed by maintenance window",
			"rule", rule.Name, "device_id", cv.DeviceID, "state", state)
		return
	}
	// 触发器依赖抑制（Zabbix trigger dependency）：上游触发器仍在问题状态时
	// 下游命中不再通知（恢复通知同样抑制，恢复由上游恢复驱动）。
	if e.hasFiringDep(ctx, rule.ID) {
		e.logger.Info("alerting: notification suppressed by trigger dependency",
			"rule", rule.Name, "device_id", cv.DeviceID, "state", state)
		return
	}
	// 抖动抑制（flapping）：resolved 后短时间内的再次 firing 大概率是指标在
	// 阈值附近波动，抑制通知防止通知轰炸。
	if state == domain.AlertStateFiring && e.flapped(rule.ID, cv.SeriesKey, time.Now()) {
		e.logger.Info("alerting: notification suppressed by flap window",
			"rule", rule.Name, "series", cv.SeriesKey)
		return
	}
	payload := e.buildPayload(ctx, rule, cv, state, existing)
	// 设置通知场景（Zabbix operation 类型）：fire=problem, resolved=recovery。
	if state == domain.AlertStateResolved {
		payload.Scene = domain.AlertSceneRecovery
	} else {
		payload.Scene = domain.AlertSceneProblem
	}
	// 图表按操作步骤配置（GraphMode/GraphWindow）在 payloadWithGraph 处理；
	// 同轮派发内共享查询缓存（同时间窗只查一次 tsdb）。
	graphCache := map[string][]domain.AlertPoint{}

	e.mu.Lock()
	actions := e.actions
	channels := e.channels
	e.mu.Unlock()

	values := e.condValuesFor(ctx, rule)
	values[domain.CondTypeDeviceGroup] = e.deviceGroupName(cv.DeviceID)
	sent := false
	for _, a := range actions {
		if !a.Enabled || a.EventSource != domain.EventSourceTrigger {
			continue
		}
		if !conditionsMatch(a, values) {
			continue
		}
		// 逐操作步骤执行：立即步骤（delay≤0）在此发送；延迟/重复步骤由
		// checkRepeatAndEscalate 按周期推进。resolved 事件只执行立即步骤。
		ops := a.EffectiveOperations()
		for _, op := range ops {
			if opDelay(op) > 0 && state == domain.AlertStateResolved {
				continue // 延迟步骤不参与恢复通知
			}
			sent = true
			e.runOperation(ctx, a, op, channels, e.payloadWithGraph(ctx, payload, cv.SeriesKey, rule.GraphWindow, op, graphCache), state, true)
		}
		// 兼容： EffectiveOperations 为空（无渠道配置）的老动作按原渠道列表发送。
		if len(ops) == 0 && len(a.ChannelIDs) > 0 {
			sent = true
			e.sendToChannels(ctx, a, domain.ActionOperation{Type: domain.OpTypeNotify, ChannelIDs: a.ChannelIDs}, channels,
				e.payloadWithGraph(ctx, payload, cv.SeriesKey, rule.GraphWindow, domain.ActionOperation{}, graphCache), true)
		}
	}

	// 兼容：未匹配任何动作的老规则，回退 webhook_url（同样经 worker 池发送）。
	if !sent && rule.WebhookURL != "" {
		p := e.payloadWithGraph(ctx, payload, cv.SeriesKey, rule.GraphWindow, domain.ActionOperation{}, graphCache)
		e.submitNotify(ctx, func(ctx context.Context) {
			ch := domain.AlertChannel{
				Name: "legacy-webhook", Type: domain.ChannelTypeWebhook, Enabled: true,
				Config: domain.ChannelConfig{"url": rule.WebhookURL},
			}
			if err := SendChannel(ctx, ch, p); err != nil {
				e.logger.Warn("alerting: legacy webhook failed", "rule", rule.Name, "err", err)
			}
		})
	}
}

// opDelay 返回操作步骤的延迟秒数（空/0/0s 均为立即执行，异常格式视为 0）。
func opDelay(op domain.ActionOperation) time.Duration {
	d, err := time.ParseDuration(strings.TrimSpace(op.Delay))
	if err != nil || d < 0 {
		return 0
	}
	return d
}

// opInterval 返回操作步骤的重复间隔秒数（空=不重复）。
func opInterval(op domain.ActionOperation) time.Duration {
	d, err := time.ParseDuration(strings.TrimSpace(op.Interval))
	if err != nil || d <= 0 {
		return 0
	}
	return d
}

// runOperation 执行单个操作步骤：优先操作级消息模板（Scene 场景），失败回退
// 动作/渠道/内置模板后按 batch 收集或直接提交 worker 池（Zabbix action operation 语义）。
func (e *Engine) runOperation(ctx context.Context, a domain.AlertAction, op domain.ActionOperation, channels map[int64]domain.AlertChannel, payload domain.AlertPayload, _ string, batch bool) {
	e.sendToChannels(ctx, a, op, channels, payload, batch)
}

// sendToChannels 将 payload 经操作的渠道列表发送：每渠道独立渲染
// 操作模板 > 动作场景模板 > 渠道场景模板 > 内置默认（Zabbix Media Type 语义）。
// batch=true（评估轮内）时收进 notifyBatch，由轮末 flushNotifyBatch 统一发送
// （支持风暴聚合）；batch=false（轮外，如自动发现）直接提交 worker 池。
func (e *Engine) sendToChannels(ctx context.Context, a domain.AlertAction, op domain.ActionOperation, channels map[int64]domain.AlertChannel, payload domain.AlertPayload, batch bool) {
	if op.MsgTitle != "" || op.MsgBody != "" {
		// 操作级模板覆盖：按当前场景渲染后写入 payload 副本
		//（sendToChannels 的 payload 是值拷贝，不影响共享结构）。
		t, b := RenderMessage(op.MsgTitle, op.MsgBody, payload)
		payload.MessageTitle, payload.MessageBody = t, b
	}
	for _, cid := range op.ChannelIDs {
		ch, ok := channels[cid]
		if !ok || !ch.Enabled {
			continue
		}
		chPayload := payload
		if payload.MessageTitle == "" && payload.MessageBody == "" {
			chPayload.MessageTitle, chPayload.MessageBody = RenderChannelFallback(a, ch, payload)
		}
		it := notifyItem{ch: ch, payload: chPayload}
		if batch {
			e.mu.Lock()
			e.notifyBatch = append(e.notifyBatch, it)
			e.mu.Unlock()
			continue
		}
		e.submitNotify(ctx, e.channelSendJob(it))
	}
}

// channelSendJob 构造单个渠道的发送任务闭包（SendChannel + 通知日志落库），
// 由 worker 池执行（G-4：发送不再裸起 goroutine）。
func (e *Engine) channelSendJob(it notifyItem) notifyJob {
	return func(ctx context.Context) {
		err := SendChannel(ctx, it.ch, it.payload)
		// 记录通知发送日志（触发器告警 / 自动发现），供日志页查看
		source := "alert"
		if it.payload.Scene == domain.AlertSceneDiscovery {
			source = "discovery"
		}
		logErr := e.store.InsertNotificationLog(ctx, storage.NotificationLog{
			Source:      source,
			ChannelID:   &it.ch.ID,
			ChannelName: it.ch.Name,
			ChannelType: it.ch.Type,
			RuleName:    it.payload.RuleName,
			DeviceID:    &it.payload.DeviceID,
			DeviceName:  it.payload.DeviceName,
			SeriesKey:   it.payload.SeriesKey,
			State:       it.payload.State,
			OK:          err == nil,
			MsgTitle:    it.payload.MessageTitle, // 渲染后的发送内容（日志页点开查看）
			MsgBody:     it.payload.MessageBody,
			Error: func() string {
				if err != nil {
					return err.Error()
				}
				return ""
			}(),
		})
		if logErr != nil {
			e.logger.Warn("alerting: write notification log failed", "err", logErr)
		}
		if err != nil {
			e.logger.Warn("alerting: channel send failed", "channel", it.ch.Name, "err", err)
		}
	}
}

// flushNotifyBatch 轮末统一发送评估轮内收集的通知（风暴聚合，F-4）：
// 按渠道分组后，problem 通知达到聚合阈值（groupThreshold，0=禁用）的渠道
// 合并为一条摘要，防止大面积故障时通知轰炸；未达阈值与恢复/更新通知逐条发送。
func (e *Engine) flushNotifyBatch(ctx context.Context) {
	e.mu.Lock()
	items := e.notifyBatch
	e.notifyBatch = nil
	threshold := e.groupThreshold
	e.mu.Unlock()
	if len(items) == 0 {
		return
	}

	// 按渠道分组（保持首次出现顺序，稳定输出）。
	order := []int64{}
	groups := map[int64][]notifyItem{}
	for _, it := range items {
		if _, ok := groups[it.ch.ID]; !ok {
			order = append(order, it.ch.ID)
		}
		groups[it.ch.ID] = append(groups[it.ch.ID], it)
	}
	for _, cid := range order {
		g := groups[cid]
		var problems, others []notifyItem
		for _, it := range g {
			if it.payload.Scene == domain.AlertSceneProblem {
				problems = append(problems, it)
			} else {
				others = append(others, it)
			}
		}
		if threshold > 0 && len(problems) >= threshold {
			e.submitNotify(ctx, e.channelSendJob(summaryItem(g[0].ch, problems)))
			e.logger.Info("alerting: notifications grouped into summary",
				"channel", g[0].ch.Name, "count", len(problems))
			continue
		}
		for _, it := range problems {
			e.submitNotify(ctx, e.channelSendJob(it))
		}
		for _, it := range others {
			e.submitNotify(ctx, e.channelSendJob(it))
		}
	}
}

// summaryItem 将同渠道的多条 problem 通知聚合为一条摘要：
// 标题「告警汇总（N 条）」，正文为首条完整内容 + 其余条目简行（超长截断）；
// 摘要不附图（多 series 图无意义且体积大），元数据以首条为锚。
func summaryItem(ch domain.AlertChannel, items []notifyItem) notifyItem {
	first := items[0].payload
	var b strings.Builder
	b.WriteString(first.MessageTitle)
	if first.MessageBody != "" {
		b.WriteString("\n")
		b.WriteString(first.MessageBody)
	}
	if len(items) > 1 {
		b.WriteString("\n\n其余 ")
		b.WriteString(strconv.Itoa(len(items) - 1))
		b.WriteString(" 条：")
		for _, it := range items[1:] {
			b.WriteString("\n· ")
			b.WriteString(it.payload.RuleName)
			if dn := it.payload.DeviceName; dn != "" {
				b.WriteString(" — ")
				b.WriteString(dn)
			}
			if it.payload.Severity != "" {
				b.WriteString(" [")
				b.WriteString(it.payload.Severity)
				b.WriteString("]")
			}
		}
	}
	out := first
	out.MessageTitle = fmt.Sprintf("告警汇总（%d 条）", len(items))
	out.MessageBody = b.String()
	if runes := []rune(out.MessageBody); len(runes) > 4000 {
		out.MessageBody = string(runes[:4000]) + "\n…"
	}
	out.Points = nil   // 摘要不附图
	out.SeriesKey = "" // 混合实例，无单一 series
	return notifyItem{ch: ch, payload: out}
}

// graphPoints 取触发指标时间窗的数据点（邮件附图用），失败静默（图表非关键路径）。
func (e *Engine) graphPoints(ctx context.Context, seriesKey string, window time.Duration) []domain.AlertPoint {
	if e.tsdb == nil || seriesKey == "" {
		return nil
	}
	now := time.Now()
	pts, err := e.tsdb.QueryBatch(ctx, []string{seriesKey}, now.Add(-window), now, 60)
	if err != nil {
		return nil
	}
	out := make([]domain.AlertPoint, 0, len(pts[seriesKey]))
	for _, p := range pts[seriesKey] {
		if !p.Valid {
			continue
		}
		out = append(out, domain.AlertPoint{TS: p.TS.Unix(), V: p.Value})
	}
	return out
}

// payloadWithGraph 按操作步骤的图表配置生成 payload 副本（对齐 Grafana 通知附图可选、
// Zabbix 操作级定制语义）：GraphMode=off 不附带；GraphWindow 覆盖默认时间窗。
// ruleWindow 是触发器级时间窗（rule.GraphWindow，模板同步），离事件源最近，覆盖
// 动作步骤配置；两者都空回退默认 1h。cache 在同一轮派发内共享，避免重复查询同一时间窗。
func (e *Engine) payloadWithGraph(ctx context.Context, base domain.AlertPayload, seriesKey string, ruleWindow string, op domain.ActionOperation, cache map[string][]domain.AlertPoint) domain.AlertPayload {
	p := base
	if strings.TrimSpace(op.GraphMode) == "off" {
		return p // 不附带图表（Points 留空，邮件正文无图）
	}
	winStr := op.GraphWindow
	if sw := strings.TrimSpace(ruleWindow); sw != "" {
		winStr = sw // 触发器级时间窗覆盖动作步骤级（Zabbix 触发器级定制语义）
	}
	win := parseGraphWindow(winStr, DefaultGraphWindow)
	key := win.String()
	if pts, ok := cache[key]; ok {
		p.Points = pts
		return p
	}
	pts := e.graphPoints(ctx, seriesKey, win)
	cache[key] = pts
	p.Points = pts
	return p
}

// condValuesFor 构造触发器事件的条件值表（条件类型 → 事件实际值）。
func (e *Engine) condValuesFor(_ context.Context, rule domain.AlertRule) map[string]string {
	return map[string]string{
		domain.CondTypeSeverity:     rule.Severity,
		domain.CondTypeGroupName:    rule.GroupName,
		domain.CondTypeTemplateName: rule.TemplateName,
		domain.CondTypeRuleName:     rule.Name,
	}
}

// deviceGroupName 返回设备所属组名（条件 device_group 匹配用，每轮刷新缓存）。
func (e *Engine) deviceGroupName(id int64) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.deviceGroups[id]
}

// conditionMatches 评估单个条件是否匹配（值表中取 cond.Type 的实际值比较）。
func conditionMatches(c domain.ActionCondition, values map[string]string) bool {
	actual, ok := values[c.Type]
	switch c.Op {
	case "eq":
		// 未进入值表的类型视为不匹配（配置了类型但不适用于该事件源）
		return ok && actual == c.Value
	case "neq":
		return !ok || actual != c.Value
	case "ge":
		// 用于严重级别：实际级别 >= 条件级别（对齐 Zabbix "Trigger severity >= N"）
		if !ok {
			return false
		}
		nv := domain.SeverityRank(actual)
		if nv > 0 && domain.SeverityRank(c.Value) > 0 {
			return nv >= domain.SeverityRank(c.Value)
		}
		return actual == c.Value
	case "like":
		// 包含匹配（大小写不敏感，对齐 Zabbix "like" 字符串条件）
		return actual != "" && strings.Contains(strings.ToLower(actual), strings.ToLower(c.Value))
	}
	return false
}

// conditionsMatch 按动作的组合方式评估条件列表：
// all=全部满足，any=任一满足；条件列表为空=匹配全部事件。
func conditionsMatch(a domain.AlertAction, values map[string]string) bool {
	conds := a.EffectiveConditions()
	if len(conds) == 0 {
		return true
	}
	if a.CalcType == "any" {
		for _, c := range conds {
			if conditionMatches(c, values) {
				return true
			}
		}
		return false
	}
	for _, c := range conds {
		if !conditionMatches(c, values) {
			return false
		}
	}
	return true
}

// buildPayload 构造告警载荷（含摘要行、设备名、图表链接，各渠道渲染时复用）。
func (e *Engine) buildPayload(ctx context.Context, rule domain.AlertRule, cv storage.CurrentValue, state string, existing *domain.AlertEvent) domain.AlertPayload {
	// inst 为可读指标名，与问题页 metric_label 同格式（组/指标 [实例标签]）：
	// 标量组无实例 → host/cpu_util；LLD 实例 → interfaces/ifOperStatus [GE0/0/0]。
	group, symbol := seriesGroupSymbol(cv.SeriesKey)
	inst := cv.Labels["ifname"]
	if inst == "" {
		inst = cv.Labels["ifdescr"]
	}
	if inst == "" {
		for _, v := range cv.Labels {
			if v != "" && !strings.HasPrefix(v, ".") {
				inst = v
				break
			}
		}
	}
	if inst == "" {
		// 无发现宏标签时回退 series 尾段实例；标量组无尾段则不显示实例段
		if parts := strings.SplitN(cv.SeriesKey, "/", 4); len(parts) == 4 {
			inst = parts[3]
		}
	}
	if group != "" && symbol != "" {
		name := group + "/" + symbol
		if inst != "" {
			name += " [" + inst + "]"
		}
		inst = name
	} // 非标准 series key（测试事件等）保留原文
	// 设备名与地址（宏 {{HOST.NAME}}/{{HOST.IP}} 与摘要用）。
	devName := fmt.Sprintf("device-%d", cv.DeviceID)
	devHost := ""
	if d, err := e.store.GetDevice(ctx, cv.DeviceID); err == nil {
		devName = d.Name
		devHost = d.Host
	}
	// 触发指标在模板卡片中的展示单位（邮件当前值/阈值带单位，跟随模板定义）。
	unit := e.unitFor(group, symbol)
	summary := fmt.Sprintf("%s %s %s 阈值 %s %s", rule.Name, state, inst, rule.Operator, valueWithUnit(rule.Threshold, unit))
	if cv.Value != nil {
		summary = fmt.Sprintf("%s %s：%s 当前值 %s %s 阈值 %s", rule.Name, state, inst, valueWithUnit(*cv.Value, unit), rule.Operator, valueWithUnit(rule.Threshold, unit))
	}
	dur := ""
	if existing != nil && state == domain.AlertStateResolved && existing.ResolvedAt != nil {
		dur = existing.ResolvedAt.Sub(existing.StartedAt).Round(time.Second).String()
	} else if existing != nil && state == domain.AlertStateFiring {
		dur = time.Since(existing.StartedAt).Round(time.Second).String()
	}
	return domain.AlertPayload{
		RuleName:   rule.Name,
		Severity:   rule.Severity,
		State:      state,
		DeviceName: devName,
		DeviceHost: devHost,
		DeviceID:   cv.DeviceID,
		GroupName:  rule.GroupName,
		SeriesKey:  cv.SeriesKey,
		Instance:   inst,
		Value:      cv.Value,
		SeriesUnit: unit,
		Threshold:  rule.Threshold,
		Operator:   rule.Operator,
		Timestamp:  time.Now(),
		Summary:    summary,
		Duration:   dur,
		GraphURL:   GraphURLFor(e.baseURL, cv.DeviceID),
	}
}

// checkRepeatAndEscalate 处理 firing 状态事件的操作推进：
// 延迟步骤到点执行；配置了 Interval 的步骤按间隔重复发送。
func (e *Engine) checkRepeatAndEscalate(ctx context.Context) error {
	events, err := e.store.ListActiveAlerts(ctx)
	if err != nil {
		return err
	}
	rules, err := e.store.ListAlertRules(ctx)
	if err != nil {
		return err
	}
	ruleByID := map[int64]domain.AlertRule{}
	for _, r := range rules {
		ruleByID[r.ID] = r
	}
	e.mu.Lock()
	actions := e.actions
	channels := e.channels
	devGroups := e.deviceGroups
	e.mu.Unlock()

	for _, ev := range events {
		if ev.State != domain.AlertStateFiring {
			continue
		}
		rule, ok := ruleByID[ev.RuleID]
		if !ok {
			continue
		}
		// 静默窗口内抑制重发/升级通知（事件照常保留，恢复后可回溯）。
		if sil, err := e.store.IsAlertSilenced(ctx, rule.ID, ev.DeviceID); err == nil && sil {
			continue
		}
		// 触发器依赖抑制：上游触发器仍在问题状态时，重发/升级同样静默。
		if e.hasFiringDep(ctx, rule.ID) {
			continue
		}
		cv := storage.CurrentValue{DeviceID: ev.DeviceID, SeriesKey: ev.SeriesKey, Value: ev.Value}
		values := map[string]string{
			domain.CondTypeSeverity:     rule.Severity,
			domain.CondTypeGroupName:    rule.GroupName,
			domain.CondTypeTemplateName: rule.TemplateName,
			domain.CondTypeRuleName:     rule.Name,
		}
		if g, ok := devGroups[ev.DeviceID]; ok {
			values[domain.CondTypeDeviceGroup] = g
		}
		payload := e.buildPayload(ctx, rule, cv, domain.AlertStateFiring, &ev)
		payload.Scene = domain.AlertSceneUpdate // 重发/延迟执行都属 update 场景
		graphCache := map[string][]domain.AlertPoint{}
		for _, a := range actions {
			if !a.Enabled || a.EventSource != domain.EventSourceTrigger {
				continue
			}
			if !conditionsMatch(a, values) {
				continue
			}
			for opIdx, op := range a.EffectiveOperations() {
				delay := opDelay(op)
				if delay <= 0 {
					continue // 立即步骤已在 dispatch 处理
				}
				// 延迟步骤：从事件开始计时（对齐 Zabbix escalation 时钟），
				// 到 delay 后执行；配置了 interval 则周期重复，否则整个问题生命周期只执行一次。
				// 步骤执行记忆存内存（重启丢失，仅影响一次性的升级记忆，可接受）。
				opKey := fmt.Sprintf("%d:%s:%d:%d", rule.ID, ev.SeriesKey, a.ID, opIdx)
				e.mu.Lock()
				last, seen := e.opRuns[opKey]
				e.mu.Unlock()
				base := ev.StartedAt
				if time.Since(base) < delay {
					continue
				}
				iv := opInterval(op)
				if seen {
					if iv <= 0 || time.Since(last) < iv {
						continue // 无重复间隔=只执行一次；间隔未到不重复
					}
				}
				e.sendToChannels(ctx, a, op, channels, e.payloadWithGraph(ctx, payload, ev.SeriesKey, rule.GraphWindow, op, graphCache), true)
				e.mu.Lock()
				e.opRuns[opKey] = time.Now()
				if len(e.opRuns) > 8192 { // 防泄漏：超限整体重置
					e.opRuns = map[string]time.Time{}
				}
				e.mu.Unlock()
				if err := e.store.MarkAlertNotified(ctx, rule.ID, ev.SeriesKey); err != nil {
					e.logger.Warn("alerting: mark notified failed", "err", err)
				}
			}
		}
	}
	return nil
}

// DispatchDiscoveryEvent 分发自动发现事件（对齐 Zabbix discovery event）：
// 事件源为 discovery 的启用动作逐个评估条件，按其立即操作步骤经渠道发送通知。
// 实现 server.DiscoveryNotifier 接口，接入点：发现任务完成、agent 自注册。
func (e *Engine) DispatchDiscoveryEvent(ctx context.Context, ev domain.DiscoveryEvent) {
	e.mu.Lock()
	actions := e.actions
	channels := e.channels
	e.mu.Unlock()

	// 规则名与设备信息按事件类型组装（复用发现场景消息模板与宏）。
	ruleName := "自动发现设备"
	devicesText := ""
	if ev.Kind == "agent" {
		ruleName = "Agent 自注册"
		devicesText = ev.DevicesJoined()
	} else {
		devicesText = ev.DevicesJoined()
	}
	payload := domain.AlertPayload{
		RuleName:         ruleName,
		Severity:         domain.AlertSeverityInfo,
		State:            domain.AlertStateResolved, // 发现事件是一次性通知，无恢复语义
		Scene:            domain.AlertSceneDiscovery,
		DeviceName:       ev.Agent,
		Summary:          discoverySummary(ev),
		Timestamp:        time.Now(),
		DiscoveryTarget:  ev.Target,
		DiscoveryAgent:   ev.Agent,
		DiscoveryDevices: devicesText,
	}
	values := map[string]string{
		domain.CondTypeTarget: ev.Target,
		domain.CondTypeAgent:  ev.Agent,
		domain.CondTypeHost:   devicesText,
	}
	for _, a := range actions {
		if !a.Enabled || a.EventSource != domain.EventSourceDiscovery {
			continue
		}
		if !conditionsMatch(a, values) {
			continue
		}
		for _, op := range a.EffectiveOperations() {
			if opDelay(op) > 0 {
				continue // 发现事件只发立即通知
			}
			// 渠道发送与通知日志由 sendToChannels 统一处理（源=来源场景）；
			// 轮外调用不走批次收集，直接提交 worker 池（batch=false）。
			e.sendToChannels(ctx, a, op, channels, payload, false)
		}
	}
}

// discoverySummary 生成发现事件摘要行。
func discoverySummary(ev domain.DiscoveryEvent) string {
	if ev.Kind == "agent" {
		return fmt.Sprintf("Agent「%s」自注册成功", ev.Agent)
	}
	return fmt.Sprintf("发现 %d 台设备（目标 %s，%s）", len(ev.Devices), ev.Target, ev.Agent)
}

// CloseProblem 手动关闭问题（对齐 Zabbix Manual close）：
// 仅在触发器开放手动关闭（manual_close=true 或恢复模式 none）时允许；
// 关闭后引擎记账（closed），条件重新为 FALSE 前不会自动恢复为 firing。
// 问题处于 firing 时立即落库 resolved；事件不存在/已恢复幂等返回。
func (e *Engine) CloseProblem(ctx context.Context, ruleID int64, seriesKey string) error {
	rules, err := e.store.ListAlertRules(ctx)
	if err != nil {
		return err
	}
	var rule *domain.AlertRule
	for i := range rules {
		if rules[i].ID == ruleID {
			rule = &rules[i]
			break
		}
	}
	if rule == nil {
		return storage.ErrNotFound
	}
	if !rule.ManualClose && rule.RecoveryMode != domain.RecoveryModeNone {
		return ErrManualCloseNotAllowed
	}
	ev, err := e.store.GetAlertEvent(ctx, ruleID, seriesKey)
	if err != nil {
		return err
	}
	if ev.State == domain.AlertStateResolved {
		return nil
	}
	if err := e.store.ResolveAlertEvent(ctx, ruleID, seriesKey); err != nil {
		return err
	}
	e.mu.Lock()
	e.closed[fmt.Sprintf("%d:%s", ruleID, seriesKey)] = true
	e.mu.Unlock()
	e.logger.Info("alerting: problem manually closed", "rule", rule.Name, "series", seriesKey)
	return nil
}

// FormatValue 将实时值转为可显示字符串。
// valueWithUnit 数值接模板单位（bps/% 等）：千位及以上用 K/M/G 缩写（与图表一致），
// 以下保留原精度；无单位时与原展示一致。
func valueWithUnit(v float64, unit string) string {
	abs := v
	if abs < 0 {
		abs = -abs
	}
	base := formatNum(v)
	if abs >= 1000 {
		base = compactNum(v)
	}
	return base + unit
}

// FormatValue 将实时值转为可显示字符串。
func FormatValue(v *float64) string {
	if v == nil {
		return "-"
	}
	return strconv.FormatFloat(*v, 'f', -1, 64)
}
