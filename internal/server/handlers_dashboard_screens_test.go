package server

import (
	"net/http/httptest"
	"testing"
)

// TestSanitizeScreenName 覆盖大屏名称清洗：trim、空串拒绝、50 字符上限、多字节字符。
func TestSanitizeScreenName(t *testing.T) {
	t.Run("合法名称保留", func(t *testing.T) {
		v, ok := sanitizeScreenName("  核心机房大屏  ")
		if !ok || v != "核心机房大屏" {
			t.Fatalf("expect trimmed name, got %q ok=%v", v, ok)
		}
	})
	t.Run("空串与纯空白拒绝", func(t *testing.T) {
		for _, bad := range []string{"", "   ", "\t\n"} {
			if v, ok := sanitizeScreenName(bad); ok {
				t.Fatalf("expect reject %q, got %q", bad, v)
			}
		}
	})
	t.Run("50 字符边界", func(t *testing.T) {
		ok50 := make([]rune, 50)
		for i := range ok50 {
			ok50[i] = '屏'
		}
		if v, ok := sanitizeScreenName(string(ok50)); !ok || len([]rune(v)) != 50 {
			t.Fatalf("expect 50 runes accepted")
		}
		bad51 := append(ok50, '超')
		if _, ok := sanitizeScreenName(string(bad51)); ok {
			t.Fatalf("expect 51 runes rejected")
		}
	})
}

// TestScreenIDRe 覆盖屏 ID 白名单：合法字符集、长度上限、非法注入字符拒绝。
func TestScreenIDRe(t *testing.T) {
	legal := []string{"s1", "s" + string(makeBase36(30)), "A-b_c9"}
	for _, id := range legal {
		if !screenIDRe.MatchString(id) {
			t.Fatalf("expect legal id %q", id)
		}
	}
	illegal := []string{"", "s t", "../x", "中文", "a+b", "s:1", string(makeBase36(33))}
	for _, id := range illegal {
		if screenIDRe.MatchString(id) {
			t.Fatalf("expect illegal id %q rejected", id)
		}
	}
}

// makeBase36 生成 n 位数字串（测试辅助，规避循环内重复字面量）。
func makeBase36(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = '1'
	}
	return b
}

// TestGenScreenID 覆盖屏 ID 生成：s 前缀、合法格式、连续生成不重复。
func TestGenScreenID(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 1000; i++ {
		id := genScreenID()
		if len(id) < 2 || id[0] != 's' {
			t.Fatalf("bad id format: %q", id)
		}
		if !screenIDRe.MatchString(id) {
			t.Fatalf("id %q not matched by screenIDRe", id)
		}
		if seen[id] {
			t.Fatalf("duplicate id: %q", id)
		}
		seen[id] = true
	}
}

// TestResolveScreenParam 覆盖布局接口 ?screen= 参数解析：缺省回退、非法格式报错、合法通过。
func TestResolveScreenParam(t *testing.T) {
	t.Run("无参数回退旧 key", func(t *testing.T) {
		r := httptest.NewRequest("GET", "/api/dashboard/layout", nil)
		id, ok := resolveScreenParam(r)
		if !ok || id != "" {
			t.Fatalf("expect empty id ok, got %q ok=%v", id, ok)
		}
	})
	t.Run("非法格式拒绝", func(t *testing.T) {
		for _, bad := range []string{"bad.id", "s%20t", "s+1"} {
			r := httptest.NewRequest("GET", "/api/dashboard/layout?screen="+bad, nil)
			if _, ok := resolveScreenParam(r); ok {
				t.Fatalf("expect invalid screen param %q rejected", bad)
			}
		}
	})
	t.Run("合法格式通过", func(t *testing.T) {
		r := httptest.NewRequest("GET", "/api/dashboard/layout?screen=s1a2b3", nil)
		id, ok := resolveScreenParam(r)
		if !ok || id != "s1a2b3" {
			t.Fatalf("expect s1a2b3, got %q ok=%v", id, ok)
		}
	})
}
