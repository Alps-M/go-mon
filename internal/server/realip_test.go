package server

// realip_test.go：可信代理解析单测（整改 B-5）。
// 覆盖：GOMON_TRUSTED_PROXIES 解析（空串/单 IP 补位/非法项忽略）、
// inTrusted 网段命中、trustedRealIP 中间件语义——直连非可信代理不采信 XFF、
// 可信代理取 XFF 链右端首个非可信地址、全可信链保留直连地址、
// 无 XFF / 畸形 XFF / 无端口 RemoteAddr 放弃改写、端口保留。
import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseTrustedProxies(t *testing.T) {
	cases := []struct {
		name string
		spec string
		want []string // 期望网段（String() 形式，顺序无关）；nil = 应返回 nil
	}{
		{"空串返回 nil", "", nil},
		{"纯空白返回 nil", "   ", nil},
		{"单 IPv4 自动补 /32", "10.0.0.5", []string{"10.0.0.5/32"}},
		{"单 IPv6 自动补 /128", "fd00::1", []string{"fd00::1/128"}},
		{"混合列表：合法网段+单 IP+非法项忽略", "10.0.0.0/8, 192.168.1.1,bad-cidr, ,fe80::/10",
			[]string{"10.0.0.0/8", "192.168.1.1/32", "fe80::/10"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ParseTrustedProxies(c.spec)
			if c.want == nil {
				if got != nil {
					t.Fatalf("spec %q → %v, want nil", c.spec, got)
				}
				return
			}
			if len(got) != len(c.want) {
				t.Fatalf("spec %q 解析出 %d 个网段 %v, want %d 个", c.spec, len(got), got, len(c.want))
			}
			gotStr := make([]string, len(got))
			for i, n := range got {
				gotStr[i] = n.String()
			}
			for _, w := range c.want {
				found := false
				for _, g := range gotStr {
					if g == w {
						found = true
					}
				}
				if !found {
					t.Fatalf("spec %q 缺少网段 %q（得到 %v）", c.spec, w, gotStr)
				}
			}
		})
	}
}

func TestInTrusted(t *testing.T) {
	trusted := ParseTrustedProxies("10.0.0.0/8,192.168.1.1,fd00::/8")
	cases := []struct {
		ip   string
		want bool
	}{
		{"10.1.2.3", true},          // 落在 10.0.0.0/8
		{"10.255.255.255", true},    // 网段末位
		{"11.0.0.1", false},         // 网段外
		{"192.168.1.1", true},       // 单 IP /32 精确命中
		{"192.168.1.2", false},      // 相邻地址不命中
		{"fd00::abc", true},         // fd00::/8 = 0xfd 前缀（fd00–fdff）内命中
		{"fdff::1", true},           // /8 网段末尾仍在 0xfd 前缀内
		{"fc00::1", false},          // 0xfc 前缀在 fd00::/8 外
		{"", false},                 // 非法 IP 不命中
	}
	for _, c := range cases {
		if got := inTrusted(net.ParseIP(c.ip), trusted); got != c.want {
			t.Fatalf("inTrusted(%q) = %v, want %v", c.ip, got, c.want)
		}
	}
	// 空可信列表：任何 IP 都不命中。
	if inTrusted(net.ParseIP("10.0.0.1"), nil) {
		t.Fatal("空可信列表不应命中任何 IP")
	}
}

// TestTrustedRealIPMiddleware 中间件对 RemoteAddr 的改写语义。
func TestTrustedRealIPMiddleware(t *testing.T) {
	trusted := ParseTrustedProxies("10.0.0.0/8, 192.168.1.1")
	probe := func(trusted []*net.IPNet, remote, xff string) string {
		var got string
		h := trustedRealIP(trusted)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got = r.RemoteAddr
		}))
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = remote
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
		return got
	}

	cases := []struct {
		name   string
		remote string
		xff    string
		want   string
	}{
		// 直连地址不在可信网段：XFF 一律不采信（防伪造绕过登录限流/审计）。
		{"直连非可信代理不采信 XFF", "203.0.113.7:5555", "9.9.9.9", "203.0.113.7:5555"},
		{"直连非可信代理多级 XFF 也不采信", "203.0.113.7:5555", "10.0.0.1, 9.9.9.9", "203.0.113.7:5555"},
		// 可信代理直连：从 XFF 链右端向左跳过可信代理，首个非可信即真实来源。
		{"可信代理取右端首个非可信", "10.0.0.5:5555", "1.2.3.4, 10.0.0.9", "1.2.3.4:5555"},
		{"可信代理链尾多代理均可信", "192.168.1.1:6666", "9.9.9.9, 10.0.0.1, 10.0.0.2", "9.9.9.9:6666"},
		// 全可信链（无真实客户端地址）：放弃改写，保留直连地址。
		{"全可信链保留直连地址", "192.168.1.1:6666", "10.0.0.1, 10.0.0.2", "192.168.1.1:6666"},
		{"无 XFF 保留直连地址", "10.0.0.5:7777", "", "10.0.0.5:7777"},
		// 链右端格式异常：放弃改写（保留直连地址，宁可保守）。
		{"畸形 XFF 放弃改写", "10.0.0.5:7777", "9.9.9.9, not-an-ip", "10.0.0.5:7777"},
		{"RemoteAddr 无端口跳过解析", "10.0.0.5", "1.2.3.4", "10.0.0.5"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := probe(trusted, c.remote, c.xff); got != c.want {
				t.Fatalf("remote=%q xff=%q → %q, want %q", c.remote, c.xff, got, c.want)
			}
		})
	}

	// 未配置可信代理（nil）：完全不采用 XFF。
	t.Run("未配置可信代理完全不采信 XFF", func(t *testing.T) {
		if got := probe(nil, "10.0.0.5:1234", "9.9.9.9"); got != "10.0.0.5:1234" {
			t.Fatalf("trusted=nil → %q, want 保留直连地址", got)
		}
	})
}
