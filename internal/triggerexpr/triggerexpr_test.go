package triggerexpr

import (
	"strings"
	"testing"
)

// squashedRewritten 归一化比较（忽略空格差异）。
func squashedRewritten(s string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' {
			return -1
		}
		return r
	}, s)
}

func TestParseParam(t *testing.T) {
	cases := []struct {
		in       string
		count    int
		duration string
		shift    string
		wantErr  bool
	}{
		{in: "", count: 0},
		{in: "5m", duration: "5m0s"},
		{in: "300", duration: "5m0s"},
		{in: "1h30m", duration: "1h30m0s"},
		{in: "1d", duration: "24h0m0s"},
		{in: "1w", duration: "168h0m0s"},
		{in: "#5", count: 5},
		{in: "5m:now-1d", duration: "5m0s", shift: "24h0m0s"},
		{in: "#10:now-1h30m", count: 10, shift: "1h30m0s"},
		{in: "5m:now/1d", wantErr: true}, // 绝对时段不支持
		{in: "5m:now+1d", wantErr: true}, // 只支持向过去位移
		{in: "#x", wantErr: true},
		{in: "5x", wantErr: true},
		{in: "1M", wantErr: true}, // 月位移不支持（趋势函数专用）
	}
	for _, c := range cases {
		p, err := ParseParam(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("ParseParam(%q) = %+v, want error", c.in, p)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseParam(%q) error: %v", c.in, err)
			continue
		}
		if p.Count != c.count {
			t.Errorf("ParseParam(%q).Count = %d, want %d", c.in, p.Count, c.count)
		}
		if c.duration != "" && p.Duration.String() != c.duration {
			t.Errorf("ParseParam(%q).Duration = %s, want %s", c.in, p.Duration, c.duration)
		}
		if c.shift != "" && p.Shift.String() != c.shift {
			t.Errorf("ParseParam(%q).Shift = %s, want %s", c.in, p.Shift, c.shift)
		}
	}
}

func TestAnalyze(t *testing.T) {
	cases := []struct {
		name      string
		in        string
		wantFn    []string // 按序的 fn/group/symbol
		wantExpr  string   // 重写后（去空格差异容忍=false）
		wantCount int
	}{
		{
			name:     "简单 last 表达式",
			in:       "last({{cpu.cpuload}}) > 5",
			wantFn:   []string{"last/cpu/cpuload"},
			wantExpr: `__z0>5`,
		},
		{
			name:     "avg 时间窗 + K 后缀",
			in:       "avg({{interfaces.ifoctets}},5m)/1024 > 10K",
			wantFn:   []string{"avg/interfaces/ifoctets"},
			wantExpr: `__z0/1024>10240`,
		},
		{
			name:     "min 与 G 后缀",
			in:       "max({{disks.free}},5m) < 10G",
			wantFn:   []string{"max/disks/free"},
			wantExpr: `__z0<10737418240`,
		},
		{
			name:     "nodata 与等号",
			in:       "nodata({{system.tick}},3m) = 1",
			wantFn:   []string{"nodata/system/tick"},
			wantExpr: `__z0==1`,
		},
		{
			name:     "last #N 与不等于",
			in:       "last({{system.cksum}},#1) <> last({{system.cksum}},#2)",
			wantFn:   []string{"last/system/cksum", "last/system/cksum"},
			wantExpr: `__z0!=__z1`,
		},
		{
			name:     "裸占位按 last 处理",
			in:       "{{interfaces.ifinutilpct}} > 80",
			wantFn:   []string{"last/interfaces/ifinutilpct"},
			wantExpr: `__z0>80`,
		},
		{
			name:     "多个不同组",
			in:       "last({{cpu.load}}) + last({{mem.util}}) > 90",
			wantFn:   []string{"last/cpu/load", "last/mem/util"},
			wantExpr: `__z0+__z1>90`,
		},
		{
			name:     "and/or/not",
			in:       "last({{a.x}}) > 5 or min({{a.x}},10m) > 2 and not last({{b.y}}) = 0",
			wantFn:   []string{"last/a/x", "min/a/x", "last/b/y"},
			wantExpr: `__z0>5 or __z1>2 and not __z2==0`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			refs, rewritten, err := Analyze(c.in)
			if err != nil {
				t.Fatalf("Analyze(%q) error: %v", c.in, err)
			}
			if len(refs) != len(c.wantFn) {
				t.Fatalf("refs = %+v", refs)
			}
			for i, want := range c.wantFn {
				got := refs[i].Fn + "/" + refs[i].Group + "/" + refs[i].Symbol
				if got != want {
					t.Errorf("ref[%d] = %s, want %s", i, got, want)
				}
			}
			if squashedRewritten(rewritten) != squashedRewritten(c.wantExpr) {
				t.Errorf("rewritten = %q, want %q", rewritten, c.wantExpr)
			}
		})
	}
}

func TestAnalyzeErrors(t *testing.T) {
	cases := []struct {
		name string
		in   string
	}{
		{"avg 无参数", "avg({{cpu.load}}) > 5"},
		{"坏参数", "avg({{cpu.load}},5x) > 5"},
		{"裸占位带非法字符", "last({{cpu!load}}) = 1"},
	}
	for _, c := range cases {
		_, _, err := Analyze(c.in)
		if err == nil {
			t.Errorf("Analyze(%q) = no error, want error", c.in)
		}
	}
}

func TestValidate(t *testing.T) {
	// 合法：函数语法 + 宏桩 + 后缀 + 运算符；compiled 后必须为 bool。
	for _, ok := range []string{
		"last({{cpu.cpuload}}) > 5",
		"avg({{interfaces.ifoctets}},5m) > {$TH}",
		"max({{disks.free}},5m) < 10G and nodata({{system.tick}},3m)<>1",
		"count({{net.err}},30m) > 5",
		"avg({{cpu.load}},1h)/avg({{cpu.load}},1h:now-1d) > 2",
		"last({{cpu.load}}) = 1",
	} {
		if err := Validate(ok, "test"); err != nil {
			t.Errorf("Validate(%q) error: %v", ok, err)
		}
	}
	// 非法：未引用指标 / 参数错 / 非布尔 / 超窗 / 占位残缺。
	for _, bad := range []string{
		"1 > 0",
		"avg({{cpu.load}},5x) > 1",
		"last({{cpu.load}}) + 1",
		"avg({{cpu.load}},72h) > 1",
		"{@cpu.load} > 1",
		"last({$VAR}) = 1",
		"last({{cpu!load}}) = 1",
		"last({{load}}) > 5",
	} {
		if err := Validate(bad, "test"); err == nil {
			t.Errorf("Validate(%q) = no error, want error", bad)
		}
	}
}

func TestRewriteOutsideStrings(t *testing.T) {
	out := rewriteOutsideStrings(`last({{a.x}})="sc=ok" and 1=2`,
		func(s string) string {
			return rewriteOperators(s)
		})
	// 字符串内容里的 = 不改写；外部的 = 改 ==（`"sc=ok"` 与 1=2 都是单等比较）。
	want := `last({{a.x}})=="sc=ok" and 1==2`
	if out != want {
		t.Errorf("rewriteOutsideStrings = %q, want %q", out, want)
	}
}
