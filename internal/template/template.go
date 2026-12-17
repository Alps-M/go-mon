// Package template 负责 SNMP 采集模板的加载、校验与编译。
// 模板以 YAML 描述（schema 对齐 snmp_exporter 的概念命名），编译产物是
// 供采集引擎执行的 domain.CollectionPlan。
package template

import (
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"go-mon/internal/domain"
)

// rate 卡聚合前过滤的合法方式集合（与 handlers_cards.seriesPassesFilters 对齐）。
var validFilterOps = map[string]bool{"contains": true, "eq": true, "neq": true, "re": true, "nre": true}

// rate 卡数值/文本条件的合法方式集合（Grafana filter-by-values 操作符族）：
// 数值族 eq/ne/gt/gte/lt/lte 作用于数值指标；文本族 contains/ncontains/re/nre 作用于文本指标值。
var validCondOps = map[string]bool{
	"eq": true, "ne": true, "gt": true, "gte": true, "lt": true, "lte": true,
	"contains": true, "ncontains": true, "re": true, "nre": true,
}

// numericCondOps 是值条件的数值族子集（Value 必须可解析为数字）。
var numericCondOps = map[string]bool{"eq": true, "ne": true, "gt": true, "gte": true, "lt": true, "lte": true}

// File 是一个模板 YAML 文件的结构。
type File struct {
	Template      string                   `yaml:"template"`          // 模板唯一名称
	Name          string                   `yaml:"name"`              // 展示名
	Kind          string                   `yaml:"kind,omitempty"`    // 模板种类：空 = SNMP；host = 主机自监控
	Extends       string                   `yaml:"extends,omitempty"` // 父模板名称（继承其采集组与卡片）
	Groups        []domain.MetricGroup     `yaml:"metric_groups"`
	Cards         []domain.CardDef         `yaml:"cards,omitempty"`          // 展示卡片定义
	Macros        map[string]string        `yaml:"macros,omitempty"`         // 模板级宏（覆盖全局同名宏，可被设备宏覆盖）
	InstanceLabel string                   `yaml:"instance_label,omitempty"` // 实例显示标签模板（Zabbix 图例风格），如 "{ifname} ({ifalias})"
	Triggers      []domain.TemplateTrigger `yaml:"triggers,omitempty"`       // 模板触发器（Zabbix 语义：触发器定义在模板上）
	Transforms    []domain.TransformDef    `yaml:"transforms,omitempty"`    // 模板级自定义预处理模板（发现列 Transforms 引用）
	// SysObjectIDMatch 声明本模板适配的设备 sysObjectID 前缀列表（Zabbix LLD 式自动挂载）：
	// 新纳管设备未手动选模板时，读取 sysObjectID 命中任一前缀即自动挂载本模板。
	// 空 = 不参与自动匹配（通用模板由用户手动挂载）。
	SysObjectIDMatch []string `yaml:"sysobjectid_match,omitempty"`
}

// Parse 将 YAML 文本解析为模板结构。
func Parse(yamlText string) (*File, error) {
	var f File
	if err := yaml.Unmarshal([]byte(yamlText), &f); err != nil {
		return nil, fmt.Errorf("template: parse yaml: %w", err)
	}
	if f.Template == "" {
		return nil, fmt.Errorf("template: missing required field %q", "template")
	}
	if err := ValidateKind(f.Kind); err != nil {
		return nil, err
	}
	return &f, nil
}

// 模板种类常量：与 devices.kind 对应（SNMP 设备 ↔ 空模板 kind，主机设备 ↔ host 模板）。
const (
	KindSNMP = ""     // 网络/SNMP 设备模板（缺省）
	KindHost = "host" // 主机自监控模板（agent hostmon 指标）
)

// ValidateKind 校验模板 kind 字段取值。
func ValidateKind(kind string) error {
	switch kind {
	case KindSNMP, KindHost:
		return nil
	default:
		return fmt.Errorf("template: unknown kind %q (want empty or \"host\")", kind)
	}
}

// UnitMap 从模板 YAML 卡片定义提取「采集组/指标」→ 展示单位映射
// （chart/ratio 卡 series 与 table 列 from=metric 的 unit 字段，如 Octets 速率 bps、
// 利用率 %）。同一指标多卡片定义时取第一个非空值。告警邮件「当前值/阈值」
// 带单位展示即引用此映射（跟随模板中的单位）。
func UnitMap(yamlText string) map[string]string {
	out := map[string]string{}
	f, err := Parse(yamlText)
	if err != nil {
		return out
	}
	for _, card := range f.Cards {
		for _, s := range card.Series {
			if s.Group == "" || s.Symbol == "" || s.Unit == "" {
				continue
			}
			key := s.Group + "/" + s.Symbol
			if _, ok := out[key]; !ok {
				out[key] = s.Unit
			}
		}
		for _, col := range card.Columns {
			if col.From != "metric" || col.Symbol == "" || col.Unit == "" {
				continue
			}
			// table 列的 group 来源于同卡片 source.group（缺省无 group 时记 symbol 键以备查）。
			group := ""
			if card.Source != nil {
				group = card.Source.Group
			}
			key := group + "/" + col.Symbol
			if _, ok := out[key]; !ok {
				out[key] = col.Unit
			}
		}
	}
	return out
}

// MetricMeta 是模板中可供展示层的元数据：指标单位、卡片指标别名、分组实例标签模板。
type MetricMeta struct {
	Units       map[string]string // "group/symbol" → 展示单位（卡片 series 与 table metric 列）
	Names       map[string]string // "group/symbol" → 卡片指标名（series label，首个非空）
	GroupLabels map[string]string // metric group 名 → 实例标签模板（模板级 instance_label）
}

// ExtractMetricMeta 从模板 YAML 提取展示元数据（拓扑连线值、系列列表的别名与单位展示）。
// 解析失败返回空 map 成员（调用方按零值回退到原始键）。
// 注：不直接命名 MetricMeta 是为了避开与同名返回类型的转换歧义。
func ExtractMetricMeta(yamlText string) MetricMeta {
	out := MetricMeta{Units: map[string]string{}, Names: map[string]string{}, GroupLabels: map[string]string{}}
	f, err := Parse(yamlText)
	if err != nil {
		return out
	}
	if f.InstanceLabel != "" {
		for _, g := range f.Groups {
			out.GroupLabels[g.Name] = f.InstanceLabel
		}
	}
	for _, card := range f.Cards {
		for _, s := range card.Series {
			if s.Group == "" || s.Symbol == "" {
				continue
			}
			key := s.Group + "/" + s.Symbol
			if s.Unit != "" {
				if _, ok := out.Units[key]; !ok {
					out.Units[key] = s.Unit
				}
			}
			if s.Label != "" {
				if _, ok := out.Names[key]; !ok {
					out.Names[key] = s.Label
				}
			}
		}
		for _, col := range card.Columns {
			if col.From != "metric" || col.Symbol == "" || col.Unit == "" {
				continue
			}
			// table 列的 group 来源于同卡片 source.group（缺省无 group 时记 symbol 键以备查）。
			group := ""
			if card.Source != nil {
				group = card.Source.Group
			}
			key := group + "/" + col.Symbol
			if _, ok := out.Units[key]; !ok {
				out.Units[key] = col.Unit
			}
		}
	}
	return out
}

// Validate 解析并校验模板 YAML（模板保存前的统一入口）：
// 检查必填字段、interval 格式、metric group 组合规则、重复定义，
// 以及 cards 对 group/symbol 的引用存在性。
func Validate(yamlText string) (*File, error) {
	f, err := Parse(yamlText)
	if err != nil {
		return nil, err
	}
	if len(f.Groups) == 0 {
		return nil, fmt.Errorf("template: no metric_groups defined")
	}
	seen := map[string]bool{}
	seriesIndex := map[string]bool{} // "group/symbol" 索引，供 cards 引用检查
	for i, t := range f.Transforms {
		if err := domain.ValidateTransformDef(fmt.Sprintf("transform %q (#%d)", t.Name, i+1), t); err != nil {
			return nil, err
		}
	}
	for i := range f.Groups {
		g := f.Groups[i]
		if seen[g.Name] {
			return nil, fmt.Errorf("template: duplicate metric group %q", g.Name)
		}
		seen[g.Name] = true
		if err := validateGroup(&g); err != nil {
			return nil, fmt.Errorf("template: group %q: %w", g.Name, err)
		}
		for _, m := range g.Metrics {
			seriesIndex[g.Name+"/"+m.Symbol] = true
		}
	}
	if err := validateCards(f.Cards, seriesIndex); err != nil {
		return nil, err
	}
	if err := ValidateTriggers(f.Triggers); err != nil {
		return nil, err
	}
	return f, nil
}

// validateCards 校验展示卡片：类型、聚合方式、数据源引用。
// seriesIndex 非 nil 时校验 group/symbol 引用存在性（采集模板内嵌 cards）；
// 为 nil 时跳过（独立卡片模板，运行时按设备实际指标匹配）。
func validateCards(cards []domain.CardDef, seriesIndex map[string]bool) error {
	// 同名同类型卡片禁止：运行时按 name+type 索引，重复会让后者覆盖前者。
	// 同名不同类型允许共存（如"流量"同时配 chart + table），运行时各自独立渲染。
	seenNameType := map[string]bool{}
	for i, c := range cards {
		where := fmt.Sprintf("card %d", i+1)
		if c.Name == "" {
			return fmt.Errorf("template: %s: name is required", where)
		}
		nt := c.Name + "\x00" + c.Type
		if seenNameType[nt] {
			return fmt.Errorf("template: %s: duplicate card name %q with same type %q", where, c.Name, c.Type)
		}
		seenNameType[nt] = true
		switch c.Type {
		case domain.CardTypeStat, domain.CardTypeChart, domain.CardTypeTable, domain.CardTypeRatio, domain.CardTypeRate, domain.CardTypeUptime:
		default:
			return fmt.Errorf("template: %s: unknown type %q (want stat|chart|table|ratio|rate|uptime)", where, c.Type)
		}
		if c.Type == domain.CardTypeUptime {
			// 在线热图卡不引用采集指标；时间窗天数 0=默认（90），显式配置须在 7~365（含 1 周）。
			if c.Days != 0 && (c.Days < 7 || c.Days > 365) {
				return fmt.Errorf("template: %s: days must be between 7 and 365 (or 0 for default)", where)
			}
			continue
		}
		switch c.Type {
		case domain.CardTypeStat, domain.CardTypeChart, domain.CardTypeRatio:
			if len(c.Series) == 0 {
				return fmt.Errorf("template: %s: series is required", where)
			}
			for _, s := range c.Series {
				if s.Symbol == "" {
					return fmt.Errorf("template: %s: series symbol is required", where)
				}
				if seriesIndex != nil && !seriesIndex[s.Group+"/"+s.Symbol] {
					return fmt.Errorf("template: %s: series %s/%s not defined in metric_groups",
						where, s.Group, s.Symbol)
				}
			}
			if c.Type == domain.CardTypeRatio && len(c.Series) > 0 && c.Series[0].Match == nil {
				return fmt.Errorf("template: %s: ratio card requires match value on first series", where)
			}
		case domain.CardTypeRate:
			if c.Rate == nil {
				return fmt.Errorf("template: %s: rate definition is required", where)
			}
			for _, side := range []struct {
				name string
				s    domain.CardSeries
			}{{"numerator", c.Rate.Numerator}, {"denominator", c.Rate.Denominator}} {
				if side.s.Symbol == "" {
					return fmt.Errorf("template: %s: rate %s symbol is required", where, side.name)
				}
				if seriesIndex != nil && !seriesIndex[side.s.Group+"/"+side.s.Symbol] {
					return fmt.Errorf("template: %s: rate %s %s/%s not defined in metric_groups",
						where, side.name, side.s.Group, side.s.Symbol)
				}
				// 聚合前过滤条件校验：全空 = 未配置（合法）；部分填写则三值必须齐全，
				// 正则方式须可编译，值条件方式须在合法集合内。
				for _, f := range side.s.Filters {
					if f.Label == "" && f.Value == "" {
						continue
					}
					if f.Label == "" || f.Value == "" || !validFilterOps[f.Op] {
						return fmt.Errorf("template: %s: rate %s filter requires label/op/value (op: contains|eq|neq|re|nre)",
							where, side.name)
					}
					if f.Op == "re" || f.Op == "nre" {
						if _, err := regexp.Compile(f.Value); err != nil {
							return fmt.Errorf("template: %s: rate %s filter regex: %v", where, side.name, err)
						}
					}
				}
				if side.s.ValueCond != nil && side.s.ValueCond.Op != "" {
					op := side.s.ValueCond.Op
					if !validCondOps[op] {
						return fmt.Errorf("template: %s: rate %s value_cond op must be eq|ne|gt|gte|lt|lte|contains|ncontains|re|nre",
							where, side.name)
					}
					// 数值族：Value 必须是数字；文本族 re/nre：正则须可编译
					if numericCondOps[op] {
						if _, err := strconv.ParseFloat(side.s.ValueCond.Value, 64); err != nil {
							return fmt.Errorf("template: %s: rate %s value_cond value must be numeric for op %s",
								where, side.name, op)
						}
					} else if op == "re" || op == "nre" {
						if _, err := regexp.Compile(side.s.ValueCond.Value); err != nil {
							return fmt.Errorf("template: %s: rate %s value_cond regex: %v", where, side.name, err)
						}
					}
				}
			}
			if c.Rate.Decimals < 0 || c.Rate.Decimals > 6 {
				return fmt.Errorf("template: %s: rate decimals must be between 0 and 6", where)
			}
		case domain.CardTypeTable:
			if c.Source == nil || c.Source.Group == "" {
				return fmt.Errorf("template: %s: source.group is required", where)
			}
		}
	}
	return nil
}

// ValidateCardDefs 校验独立卡片模板的 cards 定义（无采集组上下文，跳过引用校验）。
func ValidateCardDefs(cards []domain.CardDef) error {
	return validateCards(cards, nil)
}

// Compile 将设备挂载的模板集合编译为采集计划。
// 支持模板继承：子模板的 extends 指向父模板名称，父模板无需挂载到设备
// （从 all 全量列表解析）；合并规则为父在前、子在后，子模板同名
// metric group / 卡片覆盖父模板。无继承关系的同名组视为配置错误。
//
// 宏三层覆盖（Zabbix 语义）：全局宏 < 模板宏（macros: 段）< 设备宏，
// 编译期合并进 plan.Macros；LLD 实例宏在采集期覆盖同名静态宏。
// vars 中的全局正则用于展开过滤器中的 @name 引用。
func Compile(device domain.Device, mounted []domain.Template, all []domain.Template, authPlaintext string, vars domain.GlobalVars) (*domain.CollectionPlan, error) {
	if len(mounted) == 0 {
		return nil, fmt.Errorf("template: device %q has no template attached", device.Name)
	}

	byName := make(map[string]domain.Template, len(all))
	for _, tpl := range all {
		byName[tpl.Name] = tpl
	}
	templates := mounted

	// 宏三层合并：global < template < device（后者覆盖前者同名）。
	// 覆盖层（模板/设备）中值为空的宏视为"未设置"，回退到低层定义。
	merged := make(map[string]string, len(vars.Macros)+8)
	for k, v := range vars.Macros {
		merged[k] = v
	}
	for _, tpl := range templates {
		files, err := resolveInheritance(tpl, byName, nil)
		if err != nil {
			return nil, fmt.Errorf("template: compile %q: %w", tpl.Name, err)
		}
		for _, f := range files {
			for k, v := range f.Macros {
				if v == "" {
					continue
				}
				merged[k] = v
			}
		}
	}
	for k, v := range device.Macros {
		if v == "" {
			continue
		}
		merged[k] = v
	}

	expand := func(s string) string { return ExpandMacros(s, merged) }

	plan := &domain.CollectionPlan{
		DeviceID:    device.ID,
		LLDPEnabled: device.LLDPEnabled,
		Name:        expand(device.Name),
		Host:        expand(device.Host),
		Port:        device.Port,
		Auth: domain.SNMPAuth{
			Version:   device.Auth.Version,
			Community: expand(authPlaintext),
			V3:        device.Auth.V3,
		},
		Macros: merged,
	}
	plan.Auth.V3.UserName = expand(plan.Auth.V3.UserName)
	plan.Auth.V3.ContextName = expand(plan.Auth.V3.ContextName)
	plan.Auth.V3.AuthPass = expand(plan.Auth.V3.AuthPass)
	plan.Auth.V3.PrivPass = expand(plan.Auth.V3.PrivPass)

	// 组/卡片 → 来源模板集合（判断继承家族重复 vs 无关模板真冲突）。
	type entry struct {
		group  domain.MetricGroup
		card   domain.CardDef
		owners map[string]bool
	}
	knownGroups := map[string]*entry{}
	knownCards := map[string]*entry{}
	knownTrans := map[string]domain.TransformDef{} // 跨模板预处理定义（先挂载者保留）

	for _, tpl := range templates {
		files, err := resolveInheritance(tpl, byName, nil)
		if err != nil {
			return nil, fmt.Errorf("template: compile %q: %w", tpl.Name, err)
		}

		// 继承链内合并：自根到叶，子模板同名组/卡片覆盖父模板；
		// 同一文件内重复定义同名组视为配置错误。
		effective := map[string]domain.MetricGroup{}
		effOwner := map[string]string{}
		effectiveCards := map[string]domain.CardDef{}
		cardOwner := map[string]string{}
		chainMembers := map[string]bool{}
		var groupOrder, cardOrder []string
		effTrans := map[string]domain.TransformDef{} // 继承链内预处理定义（后定义覆盖）

		for _, f := range files {
			chainMembers[f.Template] = true
			for _, t := range f.Transforms {
				effTrans[t.Name] = t
			}
			for i := range f.Groups {
				g := f.Groups[i]
				if owner, ok := effOwner[g.Name]; ok && owner == f.Template {
					return nil, fmt.Errorf("template: duplicate metric group %q in %q", g.Name, f.Template)
				}
				if _, seen := effective[g.Name]; !seen {
					groupOrder = append(groupOrder, g.Name)
				}
				effective[g.Name] = g
				effOwner[g.Name] = f.Template
			}
			for _, c := range f.Cards {
				if _, seen := effectiveCards[c.Name]; !seen {
					cardOrder = append(cardOrder, c.Name)
				}
				effectiveCards[c.Name] = c
				cardOwner[c.Name] = f.Template
			}
		}

		// 跨模板：同名且来源链有交集（继承家族）→ 保留先挂载者；
		// 同名且无关联 → 配置错误。
		for _, name := range groupOrder {
			g := effective[name]
			if e, ok := knownGroups[name]; ok {
				if !familyOf(e.owners, chainMembers) {
					return nil, fmt.Errorf("template: duplicate metric group %q in device %q", name, device.Name)
				}
				continue
			}
			if err := validateGroup(&g); err != nil {
				return nil, fmt.Errorf("template: group %q: %w", name, err)
			}
			knownGroups[name] = &entry{group: g, owners: cloneSet(chainMembers)}
			plan.Groups = append(plan.Groups, g)
		}
		for _, name := range cardOrder {
			c := effectiveCards[name]
			if e, ok := knownCards[name]; ok {
				if !familyOf(e.owners, chainMembers) {
					return nil, fmt.Errorf("template: duplicate card %q in device %q", name, device.Name)
				}
				continue
			}
			knownCards[name] = &entry{card: c, owners: cloneSet(chainMembers)}
			plan.Cards = append(plan.Cards, c)
		}
		// 预处理定义跨模板合并：先挂载者保留（与组/卡片同名冲突语义一致）。
		for _, t := range effTrans {
			if _, ok := knownTrans[t.Name]; ok {
				continue
			}
			knownTrans[t.Name] = t
			plan.Transforms = append(plan.Transforms, t)
		}
	}

	// 全局预处理模板追加到模板级之后：引用解析顺序遍历，同名时模板级先命中
	//（模板覆盖全局，对齐模板宏覆盖全局宏的语义）。
	plan.Transforms = append(plan.Transforms, vars.Transforms...)

	// 发现列预处理引用校验：引用名必须命中内置、模板级或全局预处理定义，
	// 把拼写错误挡在保存/下发阶段而不是运行期静默跳过。
	if err := validateTransformRefs(plan); err != nil {
		return nil, err
	}

	// 编译期宏展开（Zabbix 语义）：
	// 1) 发现列/指标 OID 支持 {$X}（如 {$IFTABLE_OID} 指向不同设备族的表基 OID）
	// 2) 过滤器正则支持 @全局正则名 与 {$X}；@name 引用 expect=false 的正则时
	//    结构化置位 FilterRule.Invert（RE2 无负向预查，匹配层取反实现反向语义）
	for i := range plan.Groups {
		g := &plan.Groups[i]
		for j := range g.Discovery {
			g.Discovery[j].OID = expand(g.Discovery[j].OID)
		}
		for j := range g.Metrics {
			g.Metrics[j].OID = expand(g.Metrics[j].OID)
		}
		expandFilter(g.Filter, expand, vars.Regexes)
	}
	return plan, nil
}

// validateTransformRefs 校验计划中全部发现列的预处理引用：
// 引用名必须命中内置模板（BuiltinTransforms）或模板级自定义定义。
func validateTransformRefs(plan *domain.CollectionPlan) error {
	valid := map[string]bool{}
	for _, t := range domain.BuiltinTransforms {
		valid[t.Name] = true
	}
	for _, t := range plan.Transforms {
		valid[t.Name] = true
	}
	for _, g := range plan.Groups {
		for _, d := range g.Discovery {
			for _, name := range d.Transforms {
				if !valid[name] {
					return fmt.Errorf("template: group %q discovery %q references unknown transform %q", g.Name, d.Macro, name)
				}
			}
		}
	}
	return nil
}

// familyOf 判断两个来源集合是否有交集（同属一条继承链）。
func familyOf(a, b map[string]bool) bool {
	for owner := range b {
		if a[owner] {
			return true
		}
	}
	return false
}

func cloneSet(src map[string]bool) map[string]bool {
	out := make(map[string]bool, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// resolveInheritance 解析模板继承链（自根父到自身排序），检测循环与缺失父模板。
// maxDepth 防止过深的继承链。
func resolveInheritance(tpl domain.Template, byName map[string]domain.Template, visiting []string) ([]*File, error) {
	const maxDepth = 8
	f, err := Parse(tpl.Yaml)
	if err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	if f.Extends == "" {
		return []*File{f}, nil
	}
	if len(visiting) >= maxDepth {
		return nil, fmt.Errorf("inheritance chain too deep (max %d)", maxDepth)
	}
	for _, v := range visiting {
		if v == tpl.Name {
			return nil, fmt.Errorf("circular extends via %q", tpl.Name)
		}
	}
	parent, ok := byName[f.Extends]
	if !ok {
		return nil, fmt.Errorf("extends %q: parent template not found among device templates", f.Extends)
	}
	parentFiles, err := resolveInheritance(parent, byName, append(visiting, tpl.Name))
	if err != nil {
		return nil, err
	}
	return append(parentFiles, f), nil
}

// defaultMacos 返回所有设备共享的内置宏（当前为空；全局宏经 GlobalVars 注入）。
func defaultMacros() map[string]string {
	return map[string]string{}
}

// ExpandMacros 展开字符串中的宏引用：{$NAME} → 全局/模板/设备宏值。
// 未定义的宏引用保持原文（便于排查配置错误）。
// @name 正则引用不在此处理——过滤器场景由 expandFilter 结构化展开
// （expect=false 需要置位 Invert，RE2 无负向预查无法用纯字符串表达）。
func ExpandMacros(s string, macros map[string]string) string {
	if s == "" {
		return s
	}
	return expandGlobalMacros(s, macros)
}

// expandGlobalMacros 展开 {$NAME} 形式的宏引用。
func expandGlobalMacros(s string, macros map[string]string) string {
	if len(macros) == 0 || !strings.Contains(s, "{$") {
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

// expandFilter 展开过滤器规则：
//  1. {$X} 宏展开（设备/模板/全局宏）
//  2. @name 全局正则引用：规则正则为 "@name" 时替换为引用的表达式，
//     expect=false 时置位规则 Invert（匹配层取反，RE2 无负向预查）；
//     @name 内嵌于更大正则时按 expect=true 内联展开（false 场景返回编译错误）。
func expandFilter(f *domain.FilterDef, expand func(string) string, regexes map[string]domain.GlobalRegexDef) {
	if f == nil {
		return
	}
	for i := range f.Include {
		expandFilterRule(&f.Include[i], expand, regexes)
	}
	for i := range f.Exclude {
		expandFilterRule(&f.Exclude[i], expand, regexes)
	}
}

func expandFilterRule(r *domain.FilterRule, expand func(string) string, regexes map[string]domain.GlobalRegexDef) {
	r.Regex = expand(r.Regex)
	trimmed := strings.TrimSpace(r.Regex)
	if strings.HasPrefix(trimmed, "@") {
		name := strings.TrimPrefix(trimmed, "@")
		if def, ok := regexes[name]; ok && len(def.Subs) > 0 {
			// 整值引用：@name → 组合匹配器（Zabbix 子表达式 AND 语义）
			r.Match = &domain.GlobalRegexDef{Subs: def.Subs}
			r.Regex = ""
			return
		}
		// 未定义的 @name 保持原文，采集期按普通正则处理（必然非法并被丢弃告警）
		return
	}
	// @name 内联于更大正则：仅支持单子表达式且类型为 true/false 的定义内联展开
	if len(regexes) > 0 && strings.Contains(trimmed, "@") {
		for name, def := range regexes {
			if len(def.Subs) == 1 {
				ref := def.Subs[0]
				if ref.Type == domain.RegexTypeTrue {
					r.Regex = strings.ReplaceAll(r.Regex, "@"+name, ref.Expression)
				} else if ref.Type == domain.RegexTypeFalse {
					// 结果为假内联：无法用 RE2 表达反向，保留原样并在采集期告警丢弃
					slog.Warn("template: @name with type false cannot be inlined in a larger regex, rule dropped",
						"name", name, "regex", trimmed)
					r.Regex = ""
					return
				}
			}
		}
	}
}

// validateGroup 校验单个 metric group 的完整性与组合规则。
func validateGroup(g *domain.MetricGroup) error {
	if g.Name == "" {
		return fmt.Errorf("missing name")
	}
	if _, err := g.ParsedInterval(); err != nil {
		return err
	}
	if len(g.Metrics) == 0 {
		return fmt.Errorf("no metrics defined")
	}
	isLLD := len(g.Discovery) > 0 || len(g.Indexes) > 0
	if isLLD && len(g.Indexes) == 0 {
		return fmt.Errorf("lld group must declare indexes")
	}
	if !isLLD && g.Filter != nil {
		return fmt.Errorf("filter is only valid on lld groups")
	}
	seen := map[string]bool{}
	for _, m := range g.Metrics {
		if m.Symbol == "" || m.OID == "" {
			return fmt.Errorf("metric requires symbol and oid")
		}
		if seen[m.Symbol] {
			return fmt.Errorf("duplicate symbol %q", m.Symbol)
		}
		seen[m.Symbol] = true
	}
	return nil
}
