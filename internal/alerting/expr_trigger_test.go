package alerting

// expr_trigger_test.go：触发器表达式求解核心单测（不依赖 DB）。
// resolveAndEval 的 NaN 注入语义对齐 Zabbix unknown：操作数缺失比较恒 false，
// 全部操作数缺失 → known=false（引擎保持事件状态）。

import (
	"math"
	"testing"

	"go-mon/internal/triggerexpr"
	"go-mon/internal/tsdb"
)

// tsdbPoint 别名简化测试书写。
type tsdbPoint = tsdb.Point

type fakeResolver struct {
	vals map[string]float64 // "fn/group/symbol" → 值；缺失=unknown
}

func (f *fakeResolver) Resolve(ref triggerexpr.Ref) (float64, bool) {
	v, ok := f.vals[ref.Fn+"/"+ref.Group+"/"+ref.Symbol]
	if !ok {
		return math.NaN(), false
	}
	// 同名引用（#1/#2 等不同参数）共用一个值：fake 只验证求解管道，窗口语义由 resolver 实测覆盖
	return v, true
}

func TestResolveAndEval(t *testing.T) {
	cases := []struct {
		name      string
		expr      string
		vals      map[string]float64
		wantSat   bool
		wantKnown bool
		wantErr   bool
	}{
		{
			name: "last 大于阈值", expr: "last({{cpu.load}}) > 5",
			vals: map[string]float64{"last/cpu/load": 6}, wantSat: true, wantKnown: true,
		},
		{
			name: "last 等于阈值不算", expr: "last({{cpu.load}}) > 5",
			vals: map[string]float64{"last/cpu/load": 5}, wantSat: false, wantKnown: true,
		},
		{
			name: "avg 窗口均值", expr: "avg({{cpu.load}},5m) >= 10",
			vals: map[string]float64{"avg/cpu/load": 9.999}, wantSat: false, wantKnown: true,
		},
		{
			name: "nodata 心跳", expr: "nodata({{sys.tick}},3m) = 1",
			vals: map[string]float64{"nodata/sys/tick": 1}, wantSat: true, wantKnown: true,
		},
		{
			name: "部分未知 or：已知项主导", expr: "last({{a.x}}) > 5 or last({{b.y}}) > 5",
			vals: map[string]float64{"last/a/x": 7}, wantSat: true, wantKnown: true,
		},
		{
			name: "部分未知 or：未知项 NaN 恒 false", expr: "last({{a.x}}) > 5 or last({{b.y}}) > 5",
			vals: map[string]float64{"last/a/x": 3}, wantSat: false, wantKnown: true,
		},
		{
			name: "全部未知 = unknown", expr: "last({{a.x}}) > 5",
			vals: map[string]float64{}, wantSat: false, wantKnown: false,
		},
		{
			name: "未知乘法传播", expr: "last({{a.x}}) * 2 > 10",
			vals: map[string]float64{}, wantSat: false, wantKnown: false,
		},
		{
			name: "K/M/G 常量后缀", expr: "max({{d.free}},5m) < 10G",
			vals: map[string]float64{"max/d/free": 5e9}, wantSat: true, wantKnown: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.vals == nil {
				t.Skipf("invalid case: %s", c.name)
			}
			refs, rewritten, err := triggerexpr.Analyze(c.expr)
			if err != nil {
				t.Fatalf("Analyze(%q): %v", c.expr, err)
			}
			sat, _, known, err := resolveAndEval(refs, rewritten, &fakeResolver{vals: c.vals})
			if c.wantErr {
				if err == nil {
					t.Fatalf("want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveAndEval: %v", err)
			}
			if sat != c.wantSat || known != c.wantKnown {
				t.Fatalf("sat=%v known=%v, want sat=%v known=%v", sat, known, c.wantSat, c.wantKnown)
			}
		})
	}
}

func TestAggregate(t *testing.T) {
	mk := func(vs ...float64) []tsdbPoint {
		out := make([]tsdbPoint, len(vs))
		for i, v := range vs {
			out[i] = tsdbPoint{Value: v, Valid: true}
		}
		return out
	}
	avg, _ := aggregate("avg", mk(1, 2, 3))
	if avg != 2 {
		t.Fatalf("avg = %v", avg)
	}
	maxv, _ := aggregate("max", mk(1, 9, 3))
	if maxv != 9 {
		t.Fatalf("max = %v", maxv)
	}
	minv, _ := aggregate("min", mk(4, 9, 2))
	if minv != 2 {
		t.Fatalf("min = %v", minv)
	}
	sumv, _ := aggregate("sum", mk(1, 2))
	if sumv != 3 {
		t.Fatalf("sum = %v", sumv)
	}
	dv, _ := aggregate("delta", mk(1, 9, 3))
	if dv != 8 {
		t.Fatalf("delta = %v", dv)
	}
	// 单点 delta = 0
	d0, ok := aggregate("delta", mk(7))
	if d0 != 0 || !ok {
		t.Fatalf("delta single = %v %v", d0, ok)
	}
	// 空窗口：统计函数未知（count/nodata 例外在 Resolve 层处理）
	if _, ok := aggregate("avg", nil); ok {
		t.Fatal("empty window avg should be unknown")
	}
	// validPoints 过滤无效点
	p := mk(1, 0, 3)
	p[1].Valid = false
	vp := validPoints(p)
	if len(vp) != 2 || vp[0].Value != 1 || vp[1].Value != 3 {
		t.Fatalf("validPoints = %+v", vp)
	}
}
