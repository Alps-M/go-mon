package server

// realip.go：可信代理感知的来源地址中间件（对应整改 B-5）。
// 原实现用 gorilla middleware.RealIP 无条件信任 X-Forwarded-For——公网直连者
// 可伪造该头冒充任意 IP，绕过登录限流（按来源 IP 计数）并污染审计溯源。
// 现改为：仅当 TCP 直连地址命中可信代理网段（GOMON_TRUSTED_PROXIES，CIDR
// 逗号分隔）时，才从 XFF 链最右端向左找第一个非可信地址作为客户端真实地址；
// 未配置时完全不采用该头（直连地址即真实地址）。
import (
	"net"
	"net/http"
	"strconv"
	"strings"
)

// ParseTrustedProxies 解析逗号分隔的 CIDR 网段列表；空串返回 nil。
// 单个 IP 自动补全为 /32（IPv4）或 /128（IPv6）；非法项忽略（由调用方留痕）。
func ParseTrustedProxies(spec string) []*net.IPNet {
	if strings.TrimSpace(spec) == "" {
		return nil
	}
	var out []*net.IPNet
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if !strings.Contains(part, "/") {
			if ip := net.ParseIP(part); ip != nil {
				bits := 32
				if ip.To4() == nil {
					bits = 128
				}
				part = part + "/" + strconv.Itoa(bits)
			}
		}
		if _, n, err := net.ParseCIDR(part); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// inTrusted 报告 IP 是否命中任一可信网段。
func inTrusted(ip net.IP, trusted []*net.IPNet) bool {
	for _, n := range trusted {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// trustedRealIP 仅对可信代理返回的请求采用 X-Forwarded-For：
// 从链最右端向左跳过全部可信代理地址，第一个非可信地址即客户端真实来源
// （标准做法，防止客户端伪造的链头地址欺骗）。
func trustedRealIP(trusted []*net.IPNet) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			host, port, err := net.SplitHostPort(r.RemoteAddr)
			if err == nil && inTrusted(net.ParseIP(host), trusted) {
				if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
					parts := strings.Split(xff, ",")
					for i := len(parts) - 1; i >= 0; i-- {
						ip := net.ParseIP(strings.TrimSpace(parts[i]))
						if ip == nil {
							break // 头格式异常：放弃改写，保留直连地址
						}
						if inTrusted(ip, trusted) {
							continue // 链中的中间代理，继续向左
						}
						r.RemoteAddr = net.JoinHostPort(ip.String(), port)
						break
					}
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
