package server

import (
	"math"
	"testing"

	"go-mon/internal/domain"
	"go-mon/internal/storage"
)

// rateCV 构造一条实时值（series_key: d1/group/symbol/instance）。
func rateCV(group, symbol, instance string, v float64) storage.CurrentValue {
	val := v
	return storage.CurrentValue{
		SeriesKey: "d1/" + group + "/" + symbol + "/" + instance,
		DeviceID:  1,
		Value:     &val,
	}
}

// rateCVL 构造带发现标签的实时值（rate 卡实例匹配过滤测试用）。
func rateCVL(group, symbol, instance string, v float64, labels map[string]string) storage.CurrentValue {
	cv := rateCV(group, symbol, instance, v)
	cv.Labels = labels
	return cv
}

// TestBuildRateView 覆盖 rate 卡渲染：正常比值与取整、分母为 0、跨组匹配、小数位钳制。
func TestBuildRateView(t *testing.T) {
	cvs := []storage.CurrentValue{
		rateCV("interfaces", "ifHCInOctets", "1", 1500),
		rateCV("interfaces", "ifHCInOctets", "2", 500),
		rateCV("interfaces", "ifHCOutOctets", "1", 1000),
		rateCV("interfaces", "ifHCOutOctets", "2", 1000),
	}

	t.Run("sum 聚合相除并取 2 位小数", func(t *testing.T) {
		card := domain.CardDef{
			Name: "入/出比", Type: domain.CardTypeRate,
			Rate: &domain.CardRate{
				Numerator:   domain.CardSeries{Group: "interfaces", Symbol: "ifHCInOctets", Agg: "sum"},
				Denominator: domain.CardSeries{Group: "interfaces", Symbol: "ifHCOutOctets", Agg: "sum"},
				Decimals:    2,
			},
		}
		view := &domain.CardView{}
		buildRateView(cvs, card, view)
		if view.Rate == nil || view.Rate.Value == nil {
			t.Fatalf("expect rate value, got %+v", view.Rate)
		}
		// 分子 2000 / 分母 2000 = 1.00
		if math.Abs(*view.Rate.Value-1.0) > 1e-9 {
			t.Fatalf("expect 1.0, got %v", *view.Rate.Value)
		}
		if view.Rate.Decimals != 2 {
			t.Fatalf("expect decimals 2, got %d", view.Rate.Decimals)
		}
		if view.Rate.Numerator == nil || *view.Rate.Numerator != 2000 {
			t.Fatalf("expect numerator 2000, got %v", view.Rate.Numerator)
		}
	})

	t.Run("跨组匹配（group 留空按 symbol）", func(t *testing.T) {
		cvs2 := append([]storage.CurrentValue{}, cvs...)
		cvs2 = append(cvs2, rateCV("other", "ifHCInOctets", "9", 3000))
		card := domain.CardDef{
			Name: "跨组", Type: domain.CardTypeRate,
			Rate: &domain.CardRate{
				Numerator:   domain.CardSeries{Symbol: "ifHCInOctets", Agg: "first"},
				Denominator: domain.CardSeries{Group: "interfaces", Symbol: "ifHCOutOctets", Agg: "sum"},
				Decimals:    1,
			},
		}
		view := &domain.CardView{}
		buildRateView(cvs2, card, view)
		if view.Rate == nil || view.Rate.Value == nil {
			t.Fatalf("expect rate value, got %+v", view.Rate)
		}
		// 分子 first=1500（按 series_key 排序第一个）/ 分母 2000 = 0.75 → 1 位小数 0.8
		if math.Abs(*view.Rate.Value-0.8) > 1e-9 {
			t.Fatalf("expect 0.8, got %v", *view.Rate.Value)
		}
	})

	t.Run("分母为 0 时 value 为 nil", func(t *testing.T) {
		card := domain.CardDef{
			Name: "除零", Type: domain.CardTypeRate,
			Rate: &domain.CardRate{
				Numerator:   domain.CardSeries{Symbol: "ifHCInOctets", Agg: "sum"},
				Denominator: domain.CardSeries{Symbol: "ifHCOutOctets", Agg: "sum"},
				Decimals:    2,
			},
		}
		empty := []storage.CurrentValue{rateCV("g", "ifHCInOctets", "1", 100)}
		view := &domain.CardView{}
		buildRateView(empty, card, view)
		if view.Rate == nil || view.Rate.Value != nil {
			t.Fatalf("expect nil value when denominator missing, got %+v", view.Rate)
		}
	})

	t.Run("小数位钳制 0~6", func(t *testing.T) {
		if got := clampRateDecimals(-3); got != 0 {
			t.Fatalf("expect 0, got %d", got)
		}
		if got := clampRateDecimals(9); got != 6 {
			t.Fatalf("expect 6, got %d", got)
		}
		if got := clampRateDecimals(0); got != 0 {
			t.Fatalf("decimals 0 means integer display, got %d", got)
		}
	})

	t.Run("Grafana 式 count-if：值条件 eq + count 统计 up 数占比", func(t *testing.T) {
		// 场景：接口 up 率 = count(值==1) / count(全部)，等价 PromQL count(x==1)/count(x)
		card := domain.CardDef{
			Name: "up占比", Type: domain.CardTypeRate,
			Rate: &domain.CardRate{
				Numerator: domain.CardSeries{
					Symbol: "ifOperStatus", Agg: "count",
					ValueCond: &domain.CardValueCond{Op: "eq", Value: "1"},
				},
				Denominator: domain.CardSeries{Symbol: "ifOperStatus", Agg: "count"},
				Decimals:    2,
			},
		}
		updown := []storage.CurrentValue{
			rateCV("interfaces", "ifOperStatus", "1", 1),
			rateCV("interfaces", "ifOperStatus", "2", 1),
			rateCV("interfaces", "ifOperStatus", "3", 2),
			rateCV("interfaces", "ifOperStatus", "4", 2),
		}
		view := &domain.CardView{}
		buildRateView(updown, card, view)
		if view.Rate == nil || view.Rate.Value == nil {
			t.Fatalf("expect rate value, got %+v", view.Rate)
		}
		// up 数 2 / 总数 4 = 0.50
		if math.Abs(*view.Rate.Value-0.5) > 1e-9 {
			t.Fatalf("expect 0.5, got %v", *view.Rate.Value)
		}
		if view.Rate.Numerator == nil || *view.Rate.Numerator != 2 {
			t.Fatalf("expect numerator 2 (up count), got %v", view.Rate.Numerator)
		}
	})

	t.Run("缺 rate 定义标记 unsupported", func(t *testing.T) {
		card := domain.CardDef{Name: "无定义", Type: domain.CardTypeRate}
		view := &domain.CardView{}
		buildRateView(cvs, card, view)
		if !view.Unsupported {
			t.Fatal("expect unsupported when rate definition missing")
		}
	})

	// 聚合前过滤（实例匹配 + 值条件）：场景 = 接口名含 eth 的流量 / 含 lan 的流量
	filterCVs := []storage.CurrentValue{
		rateCVL("interfaces", "ifHCInOctets", "1", 1500, map[string]string{"ifname": "Ethernet0/1"}),
		rateCVL("interfaces", "ifHCInOctets", "2", 500, map[string]string{"ifname": "Lan0/2"}),
		rateCVL("interfaces", "ifHCInOctets", "3", 100, map[string]string{"ifname": "NULL0"}),
		rateCVL("interfaces", "ifHCOutOctets", "1", 2000, map[string]string{"ifname": "Ethernet0/1"}),
		rateCVL("interfaces", "ifHCOutOctets", "2", 250, map[string]string{"ifname": "Lan0/2"}),
		rateCVL("interfaces", "ifHCOutOctets", "3", 4000, map[string]string{"ifname": "NULL0"}),
	}

	t.Run("实例匹配 contains：只聚合接口名含 eth 的实例", func(t *testing.T) {
		card := domain.CardDef{
			Name: "eth/lan", Type: domain.CardTypeRate,
			Rate: &domain.CardRate{
				Numerator: domain.CardSeries{
					Symbol: "ifHCInOctets", Agg: "sum",
					Filters: []domain.CardFilter{{Label: "ifname", Op: "contains", Value: "eth"}},
				},
				Denominator: domain.CardSeries{
					Symbol: "ifHCInOctets", Agg: "sum",
					Filters: []domain.CardFilter{{Label: "ifname", Op: "contains", Value: "lan"}},
				},
				Decimals: 2,
			},
		}
		view := &domain.CardView{}
		buildRateView(filterCVs, card, view)
		if view.Rate == nil || view.Rate.Value == nil {
			t.Fatalf("expect rate value, got %+v", view.Rate)
		}
		// 分子 1500（Ethernet 含 eth，忽略大小写）/ 分母 500（Lan 含 lan）= 3.00
		if math.Abs(*view.Rate.Value-3.0) > 1e-9 {
			t.Fatalf("expect 3.0, got %v", *view.Rate.Value)
		}
		if view.Rate.Numerator == nil || *view.Rate.Numerator != 1500 {
			t.Fatalf("expect numerator 1500, got %v", view.Rate.Numerator)
		}
		if view.Rate.Denominator == nil || *view.Rate.Denominator != 500 {
			t.Fatalf("expect denominator 500, got %v", view.Rate.Denominator)
		}
	})

	t.Run("值条件 gt：仅大于阈值的实例计入", func(t *testing.T) {
		card := domain.CardDef{
			Name: "大流量比", Type: domain.CardTypeRate,
			Rate: &domain.CardRate{
				Numerator: domain.CardSeries{
					Symbol: "ifHCInOctets", Agg: "sum",
					ValueCond: &domain.CardValueCond{Op: "gt", Value: "800"},
				},
				Denominator: domain.CardSeries{Symbol: "ifHCInOctets", Agg: "sum"},
				Decimals:    2,
			},
		}
		view := &domain.CardView{}
		buildRateView(filterCVs, card, view)
		if view.Rate == nil || view.Rate.Value == nil {
			t.Fatalf("expect rate value, got %+v", view.Rate)
		}
		// 分子 >800 仅实例 1（1500）/ 分母全部 2100 = 0.71
		if math.Abs(*view.Rate.Value-0.71) > 1e-9 {
			t.Fatalf("expect 0.71, got %v", *view.Rate.Value)
		}
	})

	t.Run("过滤后分子无实例时 value 为 nil", func(t *testing.T) {
		card := domain.CardDef{
			Name: "过滤为空", Type: domain.CardTypeRate,
			Rate: &domain.CardRate{
				Numerator: domain.CardSeries{
					Symbol: "ifHCInOctets", Agg: "sum",
					Filters: []domain.CardFilter{{Label: "ifname", Op: "eq", Value: "不存在"}},
				},
				Denominator: domain.CardSeries{Symbol: "ifHCInOctets", Agg: "sum"},
				Decimals:    2,
			},
		}
		view := &domain.CardView{}
		buildRateView(filterCVs, card, view)
		if view.Rate == nil || view.Rate.Value != nil {
			t.Fatalf("expect nil value when filter empties numerator, got %+v", view.Rate)
		}
	})

	t.Run("空条件视为未配置（向后兼容恒通过）", func(t *testing.T) {
		card := domain.CardDef{
			Name: "空条件", Type: domain.CardTypeRate,
			Rate: &domain.CardRate{
				Numerator: domain.CardSeries{
					Symbol: "ifHCInOctets", Agg: "sum",
					Filters:   []domain.CardFilter{{Label: "", Op: "contains", Value: ""}}, // 全空=未配置
					ValueCond: &domain.CardValueCond{Op: "", Value: "0"},                   // op 空=未配置
				},
				Denominator: domain.CardSeries{Symbol: "ifHCInOctets", Agg: "sum"},
				Decimals:    2,
			},
		}
		view := &domain.CardView{}
		buildRateView(filterCVs, card, view)
		if view.Rate == nil || view.Rate.Value == nil {
			t.Fatalf("expect rate value with empty filters, got %+v", view.Rate)
		}
		// 无过滤：分子 2100 / 分母 2100 = 1.00
		if math.Abs(*view.Rate.Value-1.0) > 1e-9 {
			t.Fatalf("expect 1.0, got %v", *view.Rate.Value)
		}
	})
}
