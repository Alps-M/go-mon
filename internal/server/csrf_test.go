package server

// csrf_test.go：requireCSRFHeader 中间件单测（审计 M-1）。
// 覆盖：只读方法（GET/HEAD/OPTIONS）无头放行；写方法（POST/PUT/DELETE/PATCH）
// 必须携带 X-Requested-With: go-mon（值不区分大小写）；缺失/错值返回
// 403 + JSON 错误体。
import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// csrfProbe 构造挂接 CSRF 中间件的探针 handler（next 返回 200 以区分放行/拦截）。
func csrfProbe() http.Handler {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	return requireCSRFHeader(next)
}

func TestRequireCSRFHeader(t *testing.T) {
	cases := []struct {
		name   string
		method string
		header string // X-Requested-With 值；空串 = 不携带
		want   int
	}{
		{"GET 无头放行", http.MethodGet, "", http.StatusOK},
		{"HEAD 无头放行", http.MethodHead, "", http.StatusOK},
		{"OPTIONS 无头放行", http.MethodOptions, "", http.StatusOK},
		{"POST 缺头拒绝", http.MethodPost, "", http.StatusForbidden},
		{"PUT 错值拒绝", http.MethodPut, "evil", http.StatusForbidden},
		{"DELETE 错值拒绝", http.MethodDelete, "XMLHttpRequest", http.StatusForbidden},
		{"PATCH 正确值放行", http.MethodPatch, "go-mon", http.StatusOK},
		{"POST 头值不区分大小写", http.MethodPost, "GO-MON", http.StatusOK},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(c.method, "/api/x", nil)
			if c.header != "" {
				req.Header.Set("X-Requested-With", c.header)
			}
			rec := httptest.NewRecorder()
			csrfProbe().ServeHTTP(rec, req)
			if rec.Code != c.want {
				t.Fatalf("method=%s header=%q → %d, want %d", c.method, c.header, rec.Code, c.want)
			}
			if c.want == http.StatusForbidden {
				// 拒绝时错误体为 JSON 且提示 CSRF 保护（便于前端识别）。
				if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
					t.Fatalf("403 Content-Type = %q, want application/json", ct)
				}
				if !strings.Contains(rec.Body.String(), "CSRF") {
					t.Fatalf("403 body = %q, want 含 CSRF 提示", rec.Body.String())
				}
			}
		})
	}
}
