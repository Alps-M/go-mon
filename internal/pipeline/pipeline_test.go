package pipeline

import (
	"testing"
	"time"

	"go-mon/internal/domain"
)

var base = time.Unix(1700000000, 0)

func rateChain(t *testing.T, bits int, interval time.Duration, defs ...domain.ProcessingStep) *Chain {
	t.Helper()
	all := append([]domain.ProcessingStep{}, defs...)
	c, err := NewChain(all, bits, interval, "test")
	if err != nil {
		t.Fatalf("NewChain: %v", err)
	}
	return c
}

func TestRateFirstPointEstablishesBaseline(t *testing.T) {
	c := rateChain(t, 64, time.Minute, domain.ProcessingStep{Rate: &domain.RateConfig{}})
	if _, ok := c.Apply(Point{Value: 1000, TS: base}); ok {
		t.Fatal("first point must establish baseline, not produce a value")
	}
}

func TestRatePerSecond(t *testing.T) {
	c := rateChain(t, 64, time.Minute, domain.ProcessingStep{Rate: &domain.RateConfig{}})
	c.Apply(Point{Value: 1000, TS: base})
	// 60 秒内增长 6000 → 100/s。
	v, ok := c.Apply(Point{Value: 7000, TS: base.Add(time.Minute)})
	if !ok || v != 100 {
		t.Fatalf("rate = %v, ok = %v; want 100, true", v, ok)
	}
}

func TestRateWrapAround64(t *testing.T) {
	c := rateChain(t, 64, time.Minute, domain.ProcessingStep{Rate: &domain.RateConfig{}})
	// 回绕基准点距 2^64 留 2^32 余量（float64 在 2^64 附近仅有 2048 间隔精度，
	// 这是所有以 float64 承载 counter 的系统的共同极限）。
	last := float64(1<<64 - 1<<32)
	c.Apply(Point{Value: last, TS: base})
	v, ok := c.Apply(Point{Value: 8000, TS: base.Add(time.Minute)})
	want := (float64(1<<32) + 8000) / 60
	if !ok || v != want {
		t.Fatalf("wrap rate = %v, ok = %v; want %v", v, ok, want)
	}
}

func TestRateWrapAround32(t *testing.T) {
	c := rateChain(t, 32, time.Minute, domain.ProcessingStep{Rate: &domain.RateConfig{}})
	c.Apply(Point{Value: 1<<32 - 100, TS: base})
	v, ok := c.Apply(Point{Value: 50, TS: base.Add(time.Minute)})
	if !ok || v != 150.0/60 {
		t.Fatalf("wrap32 rate = %v, ok = %v; want %v", v, ok, 150.0/60)
	}
}

func TestRateGapProtection(t *testing.T) {
	interval := time.Minute
	c := rateChain(t, 64, interval, domain.ProcessingStep{Rate: &domain.RateConfig{}})
	c.Apply(Point{Value: 1000, TS: base})
	// 超过 2 倍间隔的缺口：该点不计值。
	if _, ok := c.Apply(Point{Value: 2000, TS: base.Add(3 * interval)}); ok {
		t.Fatal("gap point must be skipped")
	}
	// 缺口后重新建立基准，下一对正常点恢复输出。
	v, ok := c.Apply(Point{Value: 2600, TS: base.Add(4 * interval)})
	if !ok || v != 10 {
		t.Fatalf("post-gap rate = %v, ok = %v; want 10", v, ok)
	}
}

func TestDeltaPerInterval(t *testing.T) {
	c := rateChain(t, 64, time.Minute, domain.ProcessingStep{Delta: &struct{}{}})
	c.Apply(Point{Value: 100, TS: base})
	v, ok := c.Apply(Point{Value: 160, TS: base.Add(time.Minute)})
	if !ok || v != 60 {
		t.Fatalf("delta = %v, ok = %v; want 60", v, ok)
	}
}

func TestMultiplyAndDivide(t *testing.T) {
	eight := 8.0
	c := rateChain(t, 64, time.Minute,
		domain.ProcessingStep{Multiply: &eight},
		domain.ProcessingStep{Divide: &eight},
	)
	c.Apply(Point{Value: 0, TS: base})
	v, ok := c.Apply(Point{Value: 42, TS: base.Add(time.Minute)})
	if !ok || v != 42 {
		t.Fatalf("arith result = %v; want 42", v)
	}
}

func TestExprWithMacros(t *testing.T) {
	// value=1000bps、ifhighspeed=1000Mbps → 0.1%。
	c := rateChain(t, 64, time.Minute,
		domain.ProcessingStep{Multiply: floatPtr(8)},
		domain.ProcessingStep{Expr: "value / (m_ifhighspeed * 1000000) * 100"},
	)
	c.Apply(Point{Value: 0, TS: base, Macros: map[string]string{"ifhighspeed": "1000"}})
	v, ok := c.Apply(Point{
		Value:  12500, // ×8 = 100000bps
		TS:     base.Add(time.Minute),
		Macros: map[string]string{"ifhighspeed": "1000"},
	})
	if !ok {
		t.Fatal("expr point skipped unexpectedly")
	}
	// 100000 / 1e9 × 100 = 0.01。
	if v < 0.00999 || v > 0.01001 {
		t.Fatalf("utilization = %v; want ~0.01", v)
	}
}

func TestExprSkipsOnMissingMacro(t *testing.T) {
	c := rateChain(t, 64, time.Minute, domain.ProcessingStep{Expr: "value / m_missing"})
	c.Apply(Point{Value: 0, TS: base})
	if _, ok := c.Apply(Point{Value: 100, TS: base.Add(time.Minute)}); ok {
		t.Fatal("missing macro must skip the point")
	}
}

func TestRegistryReusesChain(t *testing.T) {
	r := NewRegistry()
	c1, err := r.Get("k", func() (*Chain, error) {
		return rateChain(t, 64, time.Minute, domain.ProcessingStep{Rate: &domain.RateConfig{}}), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	c2, _ := r.Get("k", func() (*Chain, error) { panic("builder must not run twice") })
	if c1 != c2 {
		t.Fatal("registry must return the cached chain")
	}
	r.Drop("k")
	_, err = r.Get("k", func() (*Chain, error) {
		return NewChain(nil, 64, time.Minute, "test")
	})
	if err != nil {
		t.Fatal(err)
	}
}

func floatPtr(f float64) *float64 { return &f }

// ---- 尖峰防御（实测 GETBULK 批次错乱场景） ----

func TestRateSpikeDefenseDropsGlitch(t *testing.T) {
	// 复现实测尖峰：正常 ~10KB/s，单点跳到 ~2e7（20M），随后恢复。
	c := rateChain(t, 64, 5*time.Second, domain.ProcessingStep{Rate: &domain.RateConfig{}})
	c.Apply(Point{Value: 0, TS: base})                          // 基准
	c.Apply(Point{Value: 55000, TS: base.Add(5 * time.Second)}) // 11000
	// 错乱点：counter 突增 1.1 亿 → rate≈2e7，应被丢弃并重置基线
	if v, ok := c.Apply(Point{Value: 55000 + 110_000_000, TS: base.Add(10 * time.Second)}); ok {
		t.Fatalf("glitch point must be dropped, got %v", v)
	}
	// 重建基准点：只建立基线，不输出
	if _, ok := c.Apply(Point{Value: 55_110_000 + 55000, TS: base.Add(15 * time.Second)}); ok {
		t.Fatal("post-spike baseline point must be skipped")
	}
	// 恢复正常输出
	v, ok := c.Apply(Point{Value: 55_165_000 + 110000, TS: base.Add(20 * time.Second)})
	if !ok || v != 22000 {
		t.Fatalf("recovered rate = %v, ok = %v; want 22000", v, ok)
	}
}

func TestRateSpikeDefenseKeepsRealBurst(t *testing.T) {
	// 带宽内真实突增（10 倍以内）不得误杀。
	c := rateChain(t, 64, 5*time.Second, domain.ProcessingStep{Rate: &domain.RateConfig{}})
	c.Apply(Point{Value: 0, TS: base})
	c.Apply(Point{Value: 55000, TS: base.Add(5 * time.Second)})                     // 11000
	v, ok := c.Apply(Point{Value: 55000 + 500_000, TS: base.Add(10 * time.Second)}) // 100000，9 倍
	if !ok || v != 100000 {
		t.Fatalf("real burst dropped: rate = %v, ok = %v", v, ok)
	}
}

func TestRateSpikeDefenseWrapExempt(t *testing.T) {
	// 回绕产生的巨量增量真实有效，必须豁免防御（回归：防御不得破坏回绕补偿）。
	// 基准点距 2^64 留 2^32 余量（float64 在 2^64 附近的精度极限，见 TestRateWrapAround64）。
	c := rateChain(t, 64, time.Minute, domain.ProcessingStep{Rate: &domain.RateConfig{}})
	c.Apply(Point{Value: float64(1<<64 - 1<<32), TS: base})
	v, ok := c.Apply(Point{Value: 8000, TS: base.Add(time.Minute)})
	want := (float64(1<<32) + 8000) / 60
	if !ok || v != want {
		t.Fatalf("wrap rate = %v, ok = %v; want %v", v, ok, want)
	}
}

func TestRateMaxConfiguredLimit(t *testing.T) {
	// 显式 max：超限丢弃（对齐 Zabbix 范围校验丢弃）。
	c := rateChain(t, 64, 5*time.Second, domain.ProcessingStep{Rate: &domain.RateConfig{Max: 1000}})
	c.Apply(Point{Value: 0, TS: base})
	c.Apply(Point{Value: 4000, TS: base.Add(5 * time.Second)}) // 800 < 1000 ✓
	if v, ok := c.Apply(Point{Value: 4000 + 100_000, TS: base.Add(10 * time.Second)}); ok {
		t.Fatalf("rate over max must be dropped, got %v", v)
	}
}
