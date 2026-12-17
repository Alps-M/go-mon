package domain

import (
	"time"

	"gopkg.in/yaml.v3"
)

// CardDef 是模板中的展示卡片定义（cards 段）：采集与展示一体定义，
// 设备挂载模板后自动获得卡片内容。类型与取值约束见 template.Validate。
type CardDef struct {
	Name      string       `yaml:"name" json:"name"`
	Type      string       `yaml:"type" json:"type"`
	Mode      string       `yaml:"mode,omitempty" json:"mode,omitempty"`
	Series    []CardSeries `yaml:"series,omitempty" json:"series,omitempty"`
	Sparkline string       `yaml:"sparkline,omitempty" json:"sparkline,omitempty"`
	Source    *CardSource  `yaml:"source,omitempty" json:"source,omitempty"`
	Columns   []CardColumn `yaml:"columns,omitempty" json:"columns,omitempty"`
	// Rate 是 rate 卡（两指标比值）的定义：分子/分母各聚合一个指标后相除。
	Rate *CardRate `yaml:"rate,omitempty" json:"rate,omitempty"`
	// Days 是 uptime 卡（在线热图）的时间窗天数；0 表示默认（90），允许 30~365。
	Days int `yaml:"days,omitempty" json:"days,omitempty"`
	// Weight 是详情页自动排布的排序权重：越大越靠前，同权重保持模板定义顺序。
	// 仅影响未手动保存布局时的默认版式（stat/ratio/rate 小卡行内同样生效）。
	Weight int `yaml:"weight,omitempty" json:"weight,omitempty"`
}

// CardRate 是「两指标比值」卡定义（分子聚合值 / 分母聚合值）：
// 先按聚合方式汇总各自信例的最新值再相除，结果保留 Decimals 位小数（0~6，默认 2）。
// 典型用途：入流量/出流量、入错包数/总包数。
type CardRate struct {
	Numerator   CardSeries `yaml:"numerator" json:"numerator"`     // 分子
	Denominator CardSeries `yaml:"denominator" json:"denominator"` // 分母
	Decimals    int        `yaml:"decimals,omitempty" json:"decimals,omitempty"`
	Label       string     `yaml:"label,omitempty" json:"label,omitempty"`
	Icon        string     `yaml:"icon,omitempty" json:"icon,omitempty"`
	Unit        string     `yaml:"unit,omitempty" json:"unit,omitempty"`
}

// CardFilter 是聚合前的实例匹配条件（Prometheus 标签匹配器风格的简化单条）：
// Label 取 "instance"（实例键本身，如 ifIndex 值）或发现宏名（ifname/ifalias/...），
// Op 为 contains/eq/neq/re/nre（re/nre = 正则包含/正则排除，锚定与否由正则自身决定）。
// Label 对应字段缺失或匹配失败 → 该实例不计入聚合；全部条件 AND 组合。
type CardFilter struct {
	Label string `yaml:"label" json:"label"`
	Op    string `yaml:"op" json:"op"`
	Value string `yaml:"value" json:"value"`
}

// CardValueCond 是实例数值条件（Grafana filter-by-values）：聚合前按指标值筛选实例。
// 数值族 op（eq/ne/gt/gte/lt/lte）作用于数值指标（Value 按 float 解析）；
// 文本族 op（contains/ncontains/re/nre）作用于文本指标值（text_value）。
// Value 统一以字符串存储：数值条件存数字文本（兼容旧 YAML 的 int/float 标量），
// 文本条件存原文。
type CardValueCond struct {
	Op    string `yaml:"op" json:"op"`
	Value string `yaml:"value" json:"value"`
}

// UnmarshalYAML 兼容旧配置的数值标量（value: 800 / value: 0.5）：转为字符串存储。
func (c *CardValueCond) UnmarshalYAML(node *yaml.Node) error {
	var raw struct {
		Op    string    `yaml:"op"`
		Value yaml.Node `yaml:"value"`
	}
	if err := node.Decode(&raw); err != nil {
		return err
	}
	c.Op = raw.Op
	c.Value = raw.Value.Value
	return nil
}

// CardSeries 引用本模板的一个指标（group + symbol），保存时校验存在性。
// 独立卡片模板中 group 可留空：匹配设备任意采集组的同名指标。
// Match 用于 ratio 卡：当指标值等于 Match 时计入分子（如 ifOperStatus==1 计为 up）。
// Smooth 开启后 chart 折线以平滑曲线渲染（Grafana 风格）。
// Stats 开启后在图表标题行显示 max/avg/last 统计值。
// Filters/ValueCond 用于 rate 卡：分子/分母聚合前先按实例标签与数值过滤（留空=不过滤）。
type CardSeries struct {
	Group  string   `yaml:"group" json:"group"`
	Symbol string   `yaml:"symbol" json:"symbol"`
	Agg    string   `yaml:"agg,omitempty" json:"agg,omitempty"`
	Label  string   `yaml:"label,omitempty" json:"label,omitempty"`
	Icon   string   `yaml:"icon,omitempty" json:"icon,omitempty"`
	Color  string   `yaml:"color,omitempty" json:"color,omitempty"`
	Unit   string   `yaml:"unit,omitempty" json:"unit,omitempty"`
	Format string   `yaml:"format,omitempty" json:"format,omitempty"`
	Match  *float64 `yaml:"match,omitempty" json:"match,omitempty"`
	Smooth bool     `yaml:"smooth,omitempty" json:"smooth,omitempty"` // 平滑曲线
	Stats  bool     `yaml:"stats,omitempty" json:"stats,omitempty"`   // 显示 max/avg/last 统计
	// Minmax 开启后：趋势数据源（5m/1h）的 min/max 以图例统计行数值形式展示，不绘制走带。
	Minmax bool `yaml:"minmax,omitempty" json:"minmax,omitempty"`
	// 聚合前过滤（rate 卡）：Filters 实例匹配（AND）+ ValueCond 数值条件，留空=不过滤。
	Filters   []CardFilter   `yaml:"filters,omitempty" json:"filters,omitempty"`
	ValueCond *CardValueCond `yaml:"value_cond,omitempty" json:"value_cond,omitempty"`
}

// CardSource 是 table 卡的 LLD 组来源。
type CardSource struct {
	Group string `yaml:"group" json:"group"`
}

// CardColumn 是 table 卡的列定义：label 从实例宏（from=label）或指标（from=metric）取值。
type CardColumn struct {
	Label  string `yaml:"label" json:"label"`
	From   string `yaml:"from" json:"from"`
	Key    string `yaml:"key,omitempty" json:"key,omitempty"`
	Symbol string `yaml:"symbol,omitempty" json:"symbol,omitempty"`
	Unit   string `yaml:"unit,omitempty" json:"unit,omitempty"`
	// Spark 开启后该数值列旁显示迷你趋势线（Grafana table sparkline cell mode）。
	// 仅 from=metric 且为数值型时生效；开关位置在模板卡片列定义里，而非页面级。
	Spark bool `yaml:"spark,omitempty" json:"spark,omitempty"`
}

// 卡片类型常量。
const (
	CardTypeStat   = "stat"
	CardTypeChart  = "chart"
	CardTypeTable  = "table"
	CardTypeRatio  = "ratio" // 实例匹配占比（match 计数式，如接口 up 率）
	CardTypeRate   = "rate"  // 两指标比值（分子聚合值 / 分母聚合值，取 N 位小数）
	CardTypeUptime = "uptime"
)

// 卡片聚合方式常量。
const (
	CardAggSum   = "sum"
	CardAggAvg   = "avg"
	CardAggMax   = "max"
	CardAggCount = "count"
	CardAggFirst = "first"
)

// chart 卡实例模式常量。
const (
	CardModePerInstance = "per-instance"
	CardModeAggregate   = "aggregate"
)

// AggOr 返回聚合方式，未指定时按 stat 卡语义取 sum。
func (s CardSeries) AggOr(def string) string {
	if s.Agg == "" {
		return def
	}
	return s.Agg
}

// ModeOr 返回 chart 卡实例模式，未指定时按逐实例渲染。
func (c CardDef) ModeOr(def string) string {
	if c.Mode == "" {
		return def
	}
	return c.Mode
}

// ---------------------------------------------------------------------------
// 卡片渲染视图（API 输出；stat 卡填 Items，chart 卡填 Series）
// ---------------------------------------------------------------------------

// CardView 是一张展示卡片的可渲染视图。
type CardView struct {
	Name        string           `json:"name"`
	Type        string           `json:"type"`
	Mode        string           `json:"mode,omitempty"`
	Days        int              `json:"days,omitempty"` // uptime 卡：热图时间窗天数
	Weight      int              `json:"weight,omitempty"` // 排序权重：越大越靠前（详情页自动排布用）
	Items       []CardItemView   `json:"items,omitempty"`
	Series      []CardSeriesView `json:"series,omitempty"`
	Rows        []CardRowView    `json:"rows,omitempty"`    // table 卡：实例行
	Columns     []string         `json:"columns,omitempty"` // table 卡：列标题
	Ratio       *CardRatioView   `json:"ratio,omitempty"`   // ratio 卡：X/Y up
	Rate        *CardRateView    `json:"rate,omitempty"`    // rate 卡：两指标比值
	Unsupported bool             `json:"unsupported,omitempty"`
}

// CardRateView 是 rate 卡的渲染视图：分子/分母聚合值与比值（已按 Decimals 取整）。
type CardRateView struct {
	Label       string   `json:"label"`
	Icon        string   `json:"icon,omitempty"`
	Value       *float64 `json:"value"` // 比值（分母为 0 或缺失时 nil）
	Numerator   *float64 `json:"numerator,omitempty"`
	Denominator *float64 `json:"denominator,omitempty"`
	Unit        string   `json:"unit,omitempty"`
	Decimals    int      `json:"decimals,omitempty"` // 结果小数位（前端展示用，默认 2）
}

// CardRatioView 是 ratio 卡的渲染视图（如"接口 5/14 up"）。
type CardRatioView struct {
	Label string `json:"label"` // 如"接口状态"
	Match int    `json:"match"` // 满足条件的实例数（分子）
	Total int    `json:"total"` // 全部实例数（分母）
	Icon  string `json:"icon,omitempty"`
}

// CardRowView 是 table 卡的一行（一个 LLD 实例）。
type CardRowView struct {
	Key   string         `json:"key"`
	Cells []CardCellView `json:"cells"`
}

// CardCellView 是 table 卡的一个单元格（from=metric 时含数值，from=label 时含文本）。
type CardCellView struct {
	Value     *float64 `json:"value,omitempty"`
	TextValue string   `json:"text_value,omitempty"`
	Unit      string   `json:"unit,omitempty"`
	// SeriesKey 仅 from=metric 时填充：该单元格对应指标的 series key，
	// 供前端按此 key 拉短时趋势画 sparkline 迷你折线（Grafana table sparkline cell mode）。
	SeriesKey string `json:"series_key,omitempty"`
	// Spark 标记该单元格应渲染迷你趋势线（源自列定义 Spark，前端据此画 sparkline）。
	Spark bool `json:"spark,omitempty"`
	// Delta 较上一次采样的变化量：当前值 - 前一个点值；仅 Spark 开启且 from=metric 时由前端填充。
	Delta *float64 `json:"delta,omitempty"`
}

// CardTemplate 是独立的卡片模板：可挂载到多台设备复用的展示定义，
// 并可关联监控模板 —— 设备挂载卡片模板后自动启用关联的采集模板（并集生效）。
// cards 的 series 中 group 可留空（匹配设备任意采集组的同名指标）。
type CardTemplate struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	TemplateIDs []int64   `json:"template_ids"`
	Cards       []CardDef `json:"cards"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// CardItemView 是 stat 卡的一个数值项。
type CardItemView struct {
	Label     string   `json:"label"`
	Icon      string   `json:"icon,omitempty"`
	Value     *float64 `json:"value"`
	TextValue string   `json:"text_value,omitempty"`
	Unit      string   `json:"unit,omitempty"`
	Format    string   `json:"format,omitempty"`
	SparkKeys []string `json:"spark_keys,omitempty"`
}

// CardSeriesView 是 chart 卡中一条 series 的可渲染信息：
// Keys 为实际 series key 列表（含实例），KeyLabels 为对应展示名。
type CardSeriesView struct {
	Label     string   `json:"label"`
	Color     string   `json:"color,omitempty"`
	Unit      string   `json:"unit,omitempty"`
	Mode      string   `json:"mode,omitempty"`
	Smooth    bool     `json:"smooth,omitempty"` // 平滑曲线渲染
	Stats     bool     `json:"stats,omitempty"`  // 图表标题行显示 max/avg/last
	Minmax    bool     `json:"minmax,omitempty"` // 趋势源图例统计行展示 min/max（不画带）
	Keys      []string `json:"keys"`
	KeyLabels []string `json:"key_labels"`
}
