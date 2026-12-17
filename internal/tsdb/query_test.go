package tsdb

// query_test.go：collectPoints 单测（整改 D-2 后半）。
// pgxRows 接口本为测试替身预留（query.go 注释），此处落 mock 实现：
// 覆盖正常点 / 纯缺口点（gapfill NULL）→ Valid=false / min-max 附带 / 多键分组。
import (
	"testing"
	"time"
)

// fakeRow 模拟一行查询结果（列序：key, ts, value, has_data, lo, hi）。
type fakeRow struct {
	key     string
	ts      time.Time
	val     *float64
	hasData bool
	lo, hi  *float64
}

// fakeRows 是 pgxRows 的内存实现。
type fakeRows struct {
	rows []fakeRow
	i    int
}

func (f *fakeRows) Next() bool { f.i++; return f.i <= len(f.rows) }

func (f *fakeRows) Scan(dest ...any) error {
	r := f.rows[f.i-1]
	*(dest[0].(*string)) = r.key
	*(dest[1].(*time.Time)) = r.ts
	*(dest[2].(**float64)) = r.val
	*(dest[3].(*bool)) = r.hasData
	*(dest[4].(**float64)) = r.lo
	*(dest[5].(**float64)) = r.hi
	return nil
}

func (f *fakeRows) Err() error { return nil }
func (f *fakeRows) Close()     {}

func fptr(v float64) *float64 { return &v }

func TestCollectPoints(t *testing.T) {
	base := time.Unix(1700000000, 0).UTC()
	rows := &fakeRows{rows: []fakeRow{
		// 正常点：数值 + min/max 附带
		{key: "d1/g1/cpu", ts: base, val: fptr(42.5), hasData: true, lo: fptr(40), hi: fptr(45)},
		// 正常点：无 min/max（单实例聚合层）
		{key: "d1/g1/cpu", ts: base.Add(time.Minute), val: fptr(43), hasData: true},
		// 纯缺口点：hasData=false 且 value NULL → Valid=false 保留时间戳
		{key: "d1/g1/cpu", ts: base.Add(2 * time.Minute)},
		// 另一个键：分组正确
		{key: "d1/g1/mem", ts: base, val: fptr(1024), hasData: true},
	}}
	got, err := collectPoints(rows)
	if err != nil {
		t.Fatalf("collectPoints: %v", err)
	}
	cpu := got["d1/g1/cpu"]
	if len(cpu) != 3 {
		t.Fatalf("cpu points: got %d want 3", len(cpu))
	}
	// 正常点：Valid + 数值 + min/max
	if !cpu[0].Valid || cpu[0].Value != 42.5 || cpu[0].Min == nil || *cpu[0].Min != 40 || cpu[0].Max == nil || *cpu[0].Max != 45 {
		t.Fatalf("cpu[0] mismatch: %+v", cpu[0])
	}
	// 无 min/max 点：Min/Max 保持 nil
	if !cpu[1].Valid || cpu[1].Min != nil || cpu[1].Max != nil {
		t.Fatalf("cpu[1] mismatch: %+v", cpu[1])
	}
	// 缺口点：Valid=false，时间戳保留（前端断线渲染）
	if cpu[2].Valid || !cpu[2].TS.Equal(base.Add(2*time.Minute)) {
		t.Fatalf("cpu[2] gap point mismatch: %+v", cpu[2])
	}
	// 多键分组
	if mem := got["d1/g1/mem"]; len(mem) != 1 || mem[0].Value != 1024 {
		t.Fatalf("mem group mismatch: %+v", mem)
	}
	// 空结果：空 map 非 nil
	empty, err := collectPoints(&fakeRows{})
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty rows: %v %v", empty, err)
	}
}
