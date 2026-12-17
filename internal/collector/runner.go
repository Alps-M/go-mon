package collector

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go-mon/internal/domain"
	"go-mon/internal/pipeline"
	"go-mon/internal/proto"
)

// RunnerConfig 是设备采集轮的运行参数。
type RunnerConfig struct {
	Timeout              time.Duration // 单请求超时
	Retries              int           // 单请求重试次数
	MaxRepetitions       int           // GETBULK 每次请求的对象数
	UnreachableThreshold int           // 连续失败多少轮后置为 unreachable
	LLDPInterval         time.Duration // LLDP 邻居轮询间隔（0 = 禁用，整改 F-3）
	// LLDPGate 全局 LLDP 采集开关（每次轮询前查询，返回 false 跳过本轮）。
	// 内置 agent 由 hub 传入（读 settings），远程 agent 为 nil = 恒开
	// （远程路径由 hub ingest 侧把门丢弃上报）。
	LLDPGate func() bool
}

// DefaultRunnerConfig 返回默认运行参数。
func DefaultRunnerConfig() RunnerConfig {
	return RunnerConfig{
		Timeout:              3 * time.Second,
		Retries:              2,
		MaxRepetitions:       25,
		UnreachableThreshold: 2,
		LLDPInterval:         5 * time.Minute,
	}
}

// groupState 是 runner 内单个 metric group 的运行时状态。
// metricLastRun 记录每个指标的独立上次采集时间（key = group/symbol），
// 支持指标的 Interval 覆盖组的 Interval（如流量 60s、错误 300s）。
type groupState struct {
	lastRun       time.Time
	metricLastRun map[string]time.Time // key: "group/symbol"
	gapSince      map[string]time.Time // key: symbol，指标静默缺口起点（采集异常检测）
}

// Runner 执行单台设备的周期采集：按各 metric group 的 interval 调度，
// 维护处理链状态与设备可用性状态机。组内串行执行，避免复用同一
// SNMP 会话时的并发问题。
type Runner struct {
	plan        domain.CollectionPlan
	cfg         RunnerConfig
	uploader    Uploader
	chains      *pipeline.Registry
	groups      map[string]*groupState
	failStreak  int
	fingerprint string // 计划内容指纹（增量下发变更检测）
	cancel      context.CancelFunc
}

// NewRunner 构造设备采集 runner。
func NewRunner(plan domain.CollectionPlan, cfg RunnerConfig, uploader Uploader, chains *pipeline.Registry, fingerprint string) *Runner {
	groups := make(map[string]*groupState, len(plan.Groups))
	for _, g := range plan.Groups {
		mr := make(map[string]time.Time, len(g.Metrics))
		for _, m := range g.Metrics {
			mr[g.Name+"/"+m.Symbol] = time.Time{}
		}
		groups[g.Name] = &groupState{metricLastRun: mr, gapSince: map[string]time.Time{}}
	}
	return &Runner{
		plan:        plan,
		cfg:         cfg,
		uploader:    uploader,
		chains:      chains,
		groups:      groups,
		fingerprint: fingerprint,
	}
}

// Fingerprint 返回 runner 的计划内容指纹（增量下发变更检测用）。
func (r *Runner) Fingerprint() string {
	return r.fingerprint
}

// Stop 请求 runner 停止（增量下发时移除/重建设备）。
func (r *Runner) Stop() {
	if r.cancel != nil {
		r.cancel()
	}
}

// Run 周期调度采集轮直到 ctx 取消。秒级 tick 检查各 group 是否到期；
// 新建 runner 的 group 因 lastRun 为零值会立即执行首轮。
//
// per-metric interval 支持：组内某指标可能比组间隔更短（如流量 5s、组 60s）。
// 此时组 tick 以组内最短 interval 为节奏触发，collectGroup 内部按 metric
// 独立的 lastRun 跳过未到期指标。如果组内所有 metric interval >= 组 interval，
// 行为不变（组 interval 控制）。
func (r *Runner) Run(ctx context.Context) {
	ctx, r.cancel = context.WithCancel(ctx)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			for i := range r.plan.Groups {
				g := &r.plan.Groups[i]
				st := r.groups[g.Name]
				groupInterval, err := g.ParsedInterval()
				if err != nil {
					continue
				}
				// 计算组内最短 interval：取 min(组 interval, 所有 metric interval)
				minInterval := groupInterval
				for _, m := range g.Metrics {
					if m.Interval != "" {
						if mi, mErr := m.ParsedMetricInterval(groupInterval); mErr == nil && mi < minInterval {
							minInterval = mi
						}
					}
				}
				if now.Sub(st.lastRun) < minInterval {
					continue
				}
				st.lastRun = now
				r.collectGroup(ctx, g, now)
			}
		}
	}
}

// collectGroup 执行一个 metric group 的采集并上报结果与设备状态。
func (r *Runner) collectGroup(ctx context.Context, g *domain.MetricGroup, now time.Time) {
	st := r.groups[g.Name]
	client, err := Dial(ClientConfig{
		Host:           r.plan.Host,
		Port:           r.plan.Port,
		Auth:           r.plan.Auth,
		Timeout:        r.cfg.Timeout,
		Retries:        r.cfg.Retries,
		MaxRepetitions: r.cfg.MaxRepetitions,
	})
	if err != nil {
		r.reportFailure(ctx, now, err)
		return
	}
	defer client.Close()

	var samples []domain.Sample
	var instances []proto.InstanceSnapshot
	var issues []proto.MetricIssue

	if len(g.Discovery) > 0 {
		samples, instances, issues, err = r.collectLLDGroup(client, g, now, st)
	} else {
		samples, issues, err = r.collectScalarGroup(client, g, now, st)
	}
	if err != nil {
		r.reportFailure(ctx, now, err)
		return
	}

	deviceID := r.plan.DeviceID
	r.uploader.SubmitSamples(ctx, proto.SampleBatch{DeviceID: deviceID, Samples: samples})
	if instances != nil {
		r.uploader.SubmitInstances(ctx, proto.InstanceSet{DeviceID: deviceID, Group: g.Name, Instances: instances})
	}
	r.failStreak = 0
	r.uploader.SubmitRealtime(ctx, proto.RealtimeUpdate{
		DeviceID:     deviceID,
		Status:       domain.DeviceAvailable,
		At:           now,
		Samples:      samples,
		Group:        g.Name,
		MetricIssues: issues,
	})
}

// collectLLDGroup 对 LLD 组执行发现与采集：
// walk 宏列与指标列，过滤实例，逐实例套用处理链。
func (r *Runner) collectLLDGroup(client *Client, g *domain.MetricGroup, now time.Time, st *groupState) ([]domain.Sample, []proto.InstanceSnapshot, []proto.MetricIssue, error) {
	interval, err := g.ParsedInterval()
	if err != nil {
		return nil, nil, nil, err
	}

	// 1. 发现列 → 每实例宏表
	macros := map[string]map[string]string{}
	for _, d := range g.Discovery {
		entries, err := client.WalkColumn(d.OID)
		if err != nil {
			return nil, nil, nil, err
		}
		for _, e := range entries {
			m := macros[e.Index]
			if m == nil {
				m = map[string]string{}
				macros[e.Index] = m
			}
			m[d.Macro] = applyDiscoverySteps(entryText(e), d, r.plan.Transforms)
		}
	}

	// 2. 合并计划级静态宏（全局/模板/设备宏）到每实例宏表（实例宏优先覆盖同名）
	if len(r.plan.Macros) > 0 {
		for _, m := range macros {
			for k, v := range r.plan.Macros {
				if _, ok := m[k]; !ok {
					m[k] = v
				}
			}
		}
	}

	// 3. 实例过滤
	kept := filterIndexes(macros, g.Filter)

	// 3. 指标列 → 每实例原始值（symbol → 单元格）
	// per-metric interval：仅采集到期指标的 OID（非覆盖或到期的指标才 Walk）
	type cell struct {
		entry ColumnEntry
	}
	values := map[string]map[string]cell{}    // index → symbol → cell
	columnBits := map[string]int{}            // symbol → 计数器位宽（取列首 PDU 类型）
	skippedMetrics := map[string]bool{}       // 本次跳过的指标（间隔未到期）
	walkedEntries := map[string]int{}         // symbol → 本轮遍历返回的单元格数（0 = OID 无数据）
	effInterval := map[string]time.Duration{} // symbol → 指标有效采样周期（rate 断点判定基准）
	for _, m := range g.Metrics {
		// 指标有效采样周期：metric interval 覆盖组 interval；解析失败视为
		// 配置异常（不采集，静默检测按「采集间隔配置无效」上报）。
		mInterval, mErr := m.ParsedMetricInterval(interval)
		if mErr != nil {
			continue
		}
		effInterval[m.Symbol] = mInterval
		// 检查 per-metric interval：非空且未到期则跳过该指标的 SNMP Walk
		if m.Interval != "" {
			last := st.metricLastRun[g.Name+"/"+m.Symbol]
			if !last.IsZero() && now.Sub(last) < mInterval {
				skippedMetrics[m.Symbol] = true
				continue
			}
			st.metricLastRun[g.Name+"/"+m.Symbol] = now
		}
		entries, err := client.WalkColumn(m.OID)
		if err != nil {
			return nil, nil, nil, err
		}
		walkedEntries[m.Symbol] = len(entries)
		for _, e := range entries {
			idx := QuoteInt(e.Index)
			vm := values[idx]
			if vm == nil {
				vm = map[string]cell{}
				values[idx] = vm
			}
			if _, ok := columnBits[m.Symbol]; !ok {
				columnBits[m.Symbol] = e.CounterBits()
			}
			vm[m.Symbol] = cell{entry: e}
		}
	}

	// 4. 逐实例产出样本
	deviceID := r.plan.DeviceID
	samples := make([]domain.Sample, 0, len(kept)*len(g.Metrics))
	instances := make([]proto.InstanceSnapshot, 0, len(kept))
	produced := map[string]int{}     // symbol → 本轮产出样本数（采集异常检测）
	chainErrs := map[string]string{} // symbol → 处理链配置错误（实例间共享同一 series 配置）
	for idx, macro := range kept {
		labels := map[string]string{"ifindex": idx}
		for k, v := range macro {
			labels[k] = v
		}
		instances = append(instances, proto.InstanceSnapshot{Key: idx, Labels: labels})

		for _, m := range g.Metrics {
			if skippedMetrics[m.Symbol] {
				continue
			}
			c, ok := values[idx][m.Symbol]
			if !ok {
				continue
			}
			sample := domain.Sample{
				SeriesKey: domain.SeriesKey(deviceID, g.Name, m.Symbol, idx),
				TS:        now,
				Labels:    labels,
			}
			raw, isNum := c.entry.Value.(float64)
			switch m.Type {
			case domain.ValueEnum:
				if !isNum {
					continue
				}
				sample.Kind = domain.SampleNumeric
				sample.Value = raw
				sample.TextValue = m.EnumValues[strconv.FormatInt(int64(raw), 10)]
				if sample.TextValue == "" {
					sample.TextValue = strconv.FormatInt(int64(raw), 10)
				}
			case domain.ValueCounter, domain.ValueGauge:
				if !isNum {
					continue
				}
				v, ok, chainErr := r.applyChain(m, columnBits[m.Symbol], effInterval[m.Symbol], raw, now, macro, sample.SeriesKey)
				if !ok {
					if chainErr != nil {
						chainErrs[m.Symbol] = "处理链配置错误: " + chainErr.Error()
					}
					continue
				}
				sample.Kind = domain.SampleNumeric
				sample.Value = v
			default:
				if !isNum {
					continue
				}
				sample.Kind = domain.SampleNumeric
				sample.Value = raw
			}
			samples = append(samples, sample)
			produced[m.Symbol]++
		}
	}

	// 5. 采集异常检测（对齐 Zabbix nodata）：到期采集却零产出的指标持续静默
	// 超过阈值后随 RealtimeUpdate 上报，恢复后随下一轮空清单自动清除。
	silent := map[string]string{}
	due := map[string]bool{}
	for _, m := range g.Metrics {
		if skippedMetrics[m.Symbol] {
			continue // 本轮未到期，缺口状态保持不变
		}
		due[m.Symbol] = true
		if _, ok := effInterval[m.Symbol]; !ok {
			silent[m.Symbol] = "采集间隔配置无效"
			continue
		}
		if produced[m.Symbol] > 0 {
			continue
		}
		if msg := chainErrs[m.Symbol]; msg != "" {
			silent[m.Symbol] = msg
		} else if walkedEntries[m.Symbol] == 0 {
			silent[m.Symbol] = "OID 遍历无返回数据"
		} else {
			silent[m.Symbol] = "采集到期但未产出样本"
		}
	}
	issues := r.flushSilentIssues(g.Name, st, now, effInterval, due, silent)
	return samples, instances, issues, nil
}

// collectScalarGroup 对标量组执行 Get 采集（sysName 等单实例对象）。
func (r *Runner) collectScalarGroup(client *Client, g *domain.MetricGroup, now time.Time, st *groupState) ([]domain.Sample, []proto.MetricIssue, error) {
	interval, err := g.ParsedInterval()
	if err != nil {
		return nil, nil, err
	}
	samples := make([]domain.Sample, 0, len(g.Metrics))
	effInterval := map[string]time.Duration{} // symbol → 指标有效采样周期
	skipped := map[string]bool{}              // 本次跳过的指标（间隔未到期）
	produced := map[string]int{}              // symbol → 本轮产出样本数
	scalarErrs := map[string]string{}         // symbol → 采集失败原因（读取失败/处理链配置错误，已带前缀）
	for _, m := range g.Metrics {
		// 指标有效采样周期：metric interval 覆盖组 interval；解析失败视为
		// 配置异常（不采集，静默检测按「采集间隔配置无效」上报）。
		mInterval, mErr := m.ParsedMetricInterval(interval)
		if mErr != nil {
			continue
		}
		effInterval[m.Symbol] = mInterval
		// per-metric interval：非空且未到期则跳过该指标
		if m.Interval != "" {
			last := st.metricLastRun[g.Name+"/"+m.Symbol]
			if !last.IsZero() && now.Sub(last) < mInterval {
				skipped[m.Symbol] = true
				continue
			}
			st.metricLastRun[g.Name+"/"+m.Symbol] = now
		}
		entry, err := client.GetScalar(m.OID)
		if err != nil {
			// 单个标量缺失不拖垮整组，跳过继续；原因记入静默检测。
			scalarErrs[m.Symbol] = "标量读取失败: " + err.Error()
			slog.Debug("collector: scalar unavailable", "symbol", m.Symbol, "err", err)
			continue
		}
		sample := domain.Sample{
			SeriesKey: domain.SeriesKey(r.plan.DeviceID, g.Name, m.Symbol, ""),
			TS:        now,
			Labels:    map[string]string{},
		}
		switch m.Type {
		case domain.ValueString:
			sample.Kind = domain.SampleText
			sample.TextValue, _ = entry.Value.(string)
		case domain.ValueTimeticks:
			raw, ok := entry.Value.(float64)
			if !ok {
				continue
			}
			sample.Kind = domain.SampleNumeric
			sample.Value = raw / 100 // TimeTicks 单位为百分之一秒
		default:
			raw, ok := entry.Value.(float64)
			if !ok {
				continue
			}
			v, ok, chainErr := r.applyChain(m, entry.CounterBits(), effInterval[m.Symbol], raw, now, r.plan.Macros, sample.SeriesKey)
			if !ok {
				if chainErr != nil {
					scalarErrs[m.Symbol] = "处理链配置错误: " + chainErr.Error()
				}
				continue
			}
			sample.Kind = domain.SampleNumeric
			sample.Value = v
		}
		samples = append(samples, sample)
		produced[m.Symbol]++
	}

	// 采集异常检测：同 LLD 路径（标量组额外区分「读取失败」与「零产出」）。
	silent := map[string]string{}
	due := map[string]bool{}
	for _, m := range g.Metrics {
		if skipped[m.Symbol] {
			continue // 本轮未到期，缺口状态保持不变
		}
		due[m.Symbol] = true
		if _, ok := effInterval[m.Symbol]; !ok {
			silent[m.Symbol] = "采集间隔配置无效"
			continue
		}
		if produced[m.Symbol] > 0 {
			continue
		}
		if msg := scalarErrs[m.Symbol]; msg != "" {
			silent[m.Symbol] = msg
		} else {
			silent[m.Symbol] = "采集到期但未产出样本"
		}
	}
	issues := r.flushSilentIssues(g.Name, st, now, effInterval, due, silent)
	return samples, issues, nil
}

// applyChain 取用（或创建）series 的处理链并执行。interval 是指标的有效采样
// 周期（metric interval 覆盖组 interval），作为 rate 步骤断点判定的基准；
// 误传组间隔会使断点判定恒真、流量类指标永久零输出（2026-11 修复）。
// 第三返回值仅在处理链创建失败（配置非法，如表达式编译不过）时非空——
// 此类错误此前被静默吞掉，指标零产出却无任何原因可查，现透传给静默检测。
// Apply 的 ok=false 是 rate 断点/回绕/尖峰丢弃等预期跳过，不算错误。
func (r *Runner) applyChain(m domain.MetricDef, bits int, interval time.Duration, raw float64, now time.Time, macros map[string]string, seriesKey string) (float64, bool, error) {
	if len(m.Processing) == 0 {
		return raw, true, nil
	}
	chain, err := r.chains.Get(seriesKey, func() (*pipeline.Chain, error) {
		return pipeline.NewChain(m.Processing, bits, interval, seriesKey)
	})
	if err != nil {
		return 0, false, err
	}
	v, ok := chain.Apply(pipeline.Point{Value: raw, TS: now, Macros: macros})
	if !ok {
		return 0, false, nil
	}
	return v, true, nil
}

// flushSilentIssues 维护组内指标静默缺口状态并返回当前应上报的采集异常：
//   - 静默指标（silent 非空）记录缺口起点，持续超过 max(3×采样周期, 1 分钟)
//     才上报（单轮抖动不告警，避免前端闪烁）；
//   - 本轮到期且正常产出的指标清除缺口；未到期指标保持现状不抖动。
func (r *Runner) flushSilentIssues(group string, st *groupState, now time.Time, effInterval map[string]time.Duration, due map[string]bool, silent map[string]string) []proto.MetricIssue {
	var issues []proto.MetricIssue
	for symbol, reason := range silent {
		threshold := 3 * effInterval[symbol]
		if threshold <= 0 || threshold < time.Minute {
			threshold = time.Minute
		}
		if st.gapSince[symbol].IsZero() {
			st.gapSince[symbol] = now
		}
		if now.Sub(st.gapSince[symbol]) >= threshold {
			issues = append(issues, proto.MetricIssue{
				Group:  group,
				Symbol: symbol,
				Reason: reason,
				Since:  st.gapSince[symbol],
			})
		}
	}
	for symbol := range st.gapSince {
		if due[symbol] {
			if _, bad := silent[symbol]; !bad {
				delete(st.gapSince, symbol)
			}
		}
	}
	return issues
}

// reportFailure 更新失败连击并推送设备状态。
func (r *Runner) reportFailure(ctx context.Context, now time.Time, err error) {
	r.failStreak++
	status := domain.DeviceAvailable
	if r.failStreak >= r.cfg.UnreachableThreshold {
		status = domain.DeviceUnreachable
	}
	r.uploader.SubmitRealtime(ctx, proto.RealtimeUpdate{
		DeviceID:  r.plan.DeviceID,
		Status:    status,
		LastError: err.Error(),
		At:        now,
	})
}

// filterIndexes 应用 include/exclude 规则：
// include 全部命中才保留；exclude 任一命中即丢弃。
func filterIndexes(macros map[string]map[string]string, f *domain.FilterDef) map[string]map[string]string {
	if f == nil {
		return macros
	}
	includes := compileRegexes(f.Include)
	excludes := compileRegexes(f.Exclude)
	out := make(map[string]map[string]string, len(macros))
	for idx, m := range macros {
		if !matchAll(includes, m) {
			continue
		}
		if matchAny(excludes, m) {
			continue
		}
		out[idx] = m
	}
	return out
}

type macroRegex struct {
	macro  string
	re     *regexp.Regexp
	global *domain.GlobalRegexDef // @name 引用的组合匹配器（Zabbix 子表达式 AND）；非 nil 时优先于 re
}

func compileRegexes(rules []domain.FilterRule) []macroRegex {
	out := make([]macroRegex, 0, len(rules))
	for _, r := range rules {
		if r.Match != nil {
			out = append(out, macroRegex{macro: r.Macro, global: r.Match})
			continue
		}
		re, err := regexp.Compile(r.Regex)
		if err != nil {
			slog.Warn("collector: invalid filter regex dropped", "macro", r.Macro, "regex", r.Regex, "err", err)
			continue
		}
		out = append(out, macroRegex{macro: r.Macro, re: re})
	}
	return out
}

// ruleMatch 判断单条规则是否命中：组合匹配器（Zabbix 语义）优先，其次普通正则。
func (r macroRegex) ruleMatch(value string) bool {
	if r.global != nil {
		return r.global.Eval(value)
	}
	return r.re.MatchString(value)
}

func matchAll(rules []macroRegex, macros map[string]string) bool {
	for _, r := range rules {
		if !r.ruleMatch(macros[r.macro]) {
			return false
		}
	}
	return true
}

func matchAny(rules []macroRegex, macros map[string]string) bool {
	for _, r := range rules {
		if r.ruleMatch(macros[r.macro]) {
			return true
		}
	}
	return false
}

// entryText 将单元格值稳定化为文本（供宏与标签使用）。
func entryText(e ColumnEntry) string {
	switch v := e.Value.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}

// applyDiscoverySteps 应用发现列文本预处理：旧式强类型 Processing 步骤
// 先执行（兼容存量模板），随后按 Transforms 引用名逐个变换
// （预处理模板语义：自定义定义优先、内置兜底）。
func applyDiscoverySteps(s string, d domain.DiscoveryDef, custom []domain.TransformDef) string {
	for _, st := range d.Processing {
		if st.Mac != nil {
			s = formatMac(s)
		}
	}
	for _, name := range d.Transforms {
		t, ok := resolveTransform(name, custom)
		if !ok {
			// 编译期已校验引用存在；此处兜底旧计划缓存等边缘场景。
			continue
		}
		s = applyTransform(s, t)
	}
	return s
}

// resolveTransform 按引用名解析预处理模板：自定义定义优先（可覆盖内置同名），
// 内置注册表兜底。
func resolveTransform(name string, custom []domain.TransformDef) (domain.TransformDef, bool) {
	for _, t := range custom {
		if t.Name == name {
			return t, true
		}
	}
	for _, t := range domain.BuiltinTransforms {
		if t.Name == name {
			return t, true
		}
	}
	return domain.TransformDef{}, false
}

// applyTransform 执行单个预处理模板（kind → 具体变换，params 按 kind 解释）。
// 新增预处理种类时在此扩展 switch 分支即可，发现列与 UI 注册表同步更新。
func applyTransform(s string, t domain.TransformDef) string {
	switch t.Kind {
	case "mac":
		return formatMac(s)
	case "mac_text":
		return formatMacText(s)
	case "trim":
		// 对齐 Zabbix Trim：默认去首尾空白，chars 参数指定自定义字符集
		if chars := t.Params["chars"]; chars != "" {
			return strings.Trim(s, chars)
		}
		return strings.TrimSpace(s)
	case "lower":
		return strings.ToLower(s)
	case "upper":
		return strings.ToUpper(s)
	case "replace":
		// 对齐 Zabbix Replace 的正则版：全部替换；参数缺失/非法保留原值
		//（保存期已校验，此处兜底旧计划缓存等边缘场景）
		re, err := regexp.Compile(t.Params["pattern"])
		if err != nil {
			return s
		}
		return re.ReplaceAllString(s, t.Params["replacement"])
	case "extract":
		// 对齐 Zabbix 正则预处理：取第一个捕获组，无捕获组取整体匹配；
		// 不匹配时保留原值（温和于 Zabbix 的丢弃策略——实例宏缺值比错值安全）
		re, err := regexp.Compile(t.Params["pattern"])
		if err != nil {
			return s
		}
		m := re.FindStringSubmatch(s)
		if len(m) == 0 {
			return s
		}
		if re.NumSubexp() > 0 {
			return m[1]
		}
		return m[0]
	default:
		return s
	}
}

// formatMac 把 OctetString 原始字节格式化为冒号分隔的大写 MAC
// （snmp_exporter 对 PhysAddress 类型的转换语义）。Go 的 string↔[]byte
// 转换无损，可从 entryText 的 string 形态还原字节。
// 线缆层 OctetString 无法区分二进制 MAC 与等长文本，采用启发式：
// 真实 MAC 字节几乎必然含不可打印字节（<0x20 或 >0x7E），6 字节全部
// 可打印的更可能是恰好 6 字符的文本（如 "7F-AP3"）——保持原样避免误转。
// 非 6 字节（已格式化文本、空值）同样原样返回，保证步骤幂等、可重复执行。
func formatMac(s string) string {
	b := []byte(s)
	if len(b) != 6 {
		return s
	}
	for _, c := range b {
		if c < 0x20 || c > 0x7E {
			return fmt.Sprintf("%02X:%02X:%02X:%02X:%02X:%02X", b[0], b[1], b[2], b[3], b[4], b[5])
		}
	}
	return s
}

// macTextRe 匹配剥离分隔符后恰为 12 位十六进制的文本 MAC。
var macTextRe = regexp.MustCompile(`^[0-9a-fA-F]{12}$`)

// formatMacText 把十六进制文本 MAC 归一化为小写冒号格式：
// 72a6f1958b34 / 72-A6-F1-95-8B-34 / 72a6.f195.8b34 → 72:a6:f1:95:8b:34。
// 处理前剥离空白与常见分隔符（冒号/连字符/点），仅当剩余字符恰为
// 12 位十六进制（6 字节）才转换；其余（普通文本、空值、长度不符）
// 原样返回，保证步骤幂等、可重复执行。与内置 mac（OctetString 二进制
// 启发式）互补：设备返回 hex 文本串时用本模板。
func formatMacText(s string) string {
	hex := strings.Map(func(r rune) rune {
		if strings.ContainsRune(":-. \t\r\n", r) {
			return -1 // 剥离常见分隔符与空白
		}
		return r
	}, s)
	if !macTextRe.MatchString(hex) {
		return s
	}
	h := strings.ToLower(hex)
	return h[0:2] + ":" + h[2:4] + ":" + h[4:6] + ":" + h[6:8] + ":" + h[8:10] + ":" + h[10:12]
}
