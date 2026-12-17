package storage

// naturalLess 端口名自然序单测：字典序会把 GE1/0/10 排到 GE1/0/2 前，数字段按数值比。
import "testing"

func TestNaturalLess(t *testing.T) {
	cases := []struct {
		a, b string
		want bool // a < b
	}{
		{"GE1/0/2", "GE1/0/10", true}, // 数字段数值比（字典序会反）
		{"GE1/0/10", "GE1/0/2", false},
		{"GE1/0/9", "GE1/0/10", true},
		{"26", "100", true}, // 纯数字端口编号（lldpRemLocalPortNum）
		{"XGE1/0/2", "XGE1/0/23", true},
		{"GE1/0/2", "GE1/0/2", false},  // 相等：既不 < 也不 >，稳定性由 SliceStable 保证
		{"GE1/0/2", "GE1/1/2", true},   // 数字段外前缀比较
		{"GE1/0/2", "GE1/0/2-1", true}, // 前缀串短者在前
		{"2", "GE1/0/2", true},         // 数字 vs 非数字开头按字节比
		{"", "GE1/0/2", true},          // 空串最前
		{"03", "2", false},             // 数值 3 > 2，前导零不影响数值
	}
	for _, c := range cases {
		if got := naturalLess(c.a, c.b); got != c.want {
			t.Errorf("naturalLess(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
