package server

// csrf.go：写操作 CSRF 防护（审计 M-1，自定义头方案）。
// 语义：跨站表单/简单跨站请求无法携带自定义头；要求写方法（POST/PUT/DELETE/PATCH）
// 携带 X-Requested-With: go-mon（值恒定即可——防护来自"无法伪造自定义头"本身）。
// 豁免：登录/登出（登录前无会话可保护；登出幂等无害）、8091 agent 互联
// （token 认证非 cookie，无 CSRF 面）、GET/HEAD/OPTIONS（只读）。
import (
	"net/http"
	"strings"
)

const csrfHeader = "X-Requested-With"
const csrfHeaderValue = "go-mon"

// requireCSRFHeader 校验写方法的自定义头。只读方法直接放行。
func requireCSRFHeader(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if !strings.EqualFold(r.Header.Get(csrfHeader), csrfHeaderValue) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"missing X-Requested-With header (CSRF protection)"}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}
