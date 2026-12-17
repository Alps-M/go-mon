package authz

// authz_test.go：RBAC 权限判定纯逻辑单测。
// 覆盖：权限注册表（非空、key 唯一、元数据完整、All() 返回副本）、
// IsValidKey 注册判定、Perms.Has 精确/通配/前缀不误命中、
// UserContext 上下文往返、RequirePerm 中间件 401/403/放行与错误体内容。
import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAllPermissionsRegistry(t *testing.T) {
	all := All()
	if len(all) == 0 {
		t.Fatal("权限注册表不应为空")
	}
	seen := map[string]bool{}
	for _, p := range all {
		if p.Key == "" {
			t.Fatal("权限点 key 不能为空")
		}
		if seen[p.Key] {
			t.Fatalf("权限点重复注册: %s", p.Key)
		}
		seen[p.Key] = true
		if p.Desc == "" || p.Module == "" {
			t.Fatalf("权限点 %s 元数据不完整: %+v", p.Key, p)
		}
	}
	// 返回副本：外部修改不得影响注册表。
	all[0].Key = "tampered"
	if !IsValidKey("devices:read") {
		t.Fatal("修改 All() 返回值不应影响注册表")
	}
}

func TestIsValidKey(t *testing.T) {
	for _, k := range []string{"devices:read", "devices:manage", "users:manage", "topology:manage", "alerts:read"} {
		if !IsValidKey(k) {
			t.Fatalf("%q 应为已注册权限点", k)
		}
	}
	for _, k := range []string{"", "devices", "devices:write", "Devices:Read", "*"} {
		if IsValidKey(k) {
			t.Fatalf("%q 不应判定为已注册", k)
		}
	}
}

func TestPermsHas(t *testing.T) {
	cases := []struct {
		name  string
		perms Perms
		key   string
		want  bool
	}{
		{"空权限集", Perms{}, "devices:read", false},
		{"精确命中", Perms{"devices:read", "alerts:read"}, "devices:read", true},
		{"未授权点", Perms{"devices:read"}, "alerts:manage", false},
		{"通配", Perms{"*"}, "anything:at:all", true},
		{"通配与精确并存", Perms{"devices:read", "*"}, "users:manage", true},
		{"相似前缀不误命中", Perms{"devices:read"}, "devices:readx", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.perms.Has(c.key); got != c.want {
				t.Fatalf("Perms(%v).Has(%q) = %v, want %v", c.perms, c.key, got, c.want)
			}
		})
	}
}

func TestUserContextRoundTrip(t *testing.T) {
	uc := UserContext{
		UserID:         3,
		Username:       "op",
		Role:           "operator",
		Permissions:    Perms{"devices:read"},
		ScopeMode:      "groups",
		ScopeGroups:    []int64{1, 0}, // 含 0（全部设备）哨兵值需原样保留
		ScopeDeviceIDs: []int64{11, 12},
	}
	got, ok := FromContext(WithContext(context.Background(), uc))
	if !ok || got.UserID != 3 || got.Username != "op" || got.Role != "operator" ||
		len(got.Permissions) != 1 || got.ScopeMode != "groups" ||
		len(got.ScopeGroups) != 2 || got.ScopeGroups[1] != 0 ||
		len(got.ScopeDeviceIDs) != 2 || got.ScopeDeviceIDs[1] != 12 {
		t.Fatalf("上下文往返不符: ok=%v got=%+v", ok, got)
	}
	if _, ok := FromContext(context.Background()); ok {
		t.Fatal("无用户上下文应返回 false")
	}
}

// TestRequirePerm 中间件访问控制。
func TestRequirePerm(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	probe := func(uc *UserContext, key string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/x", nil)
		if uc != nil {
			req = req.WithContext(WithContext(req.Context(), *uc))
		}
		rec := httptest.NewRecorder()
		RequirePerm(key)(next).ServeHTTP(rec, req)
		return rec
	}

	// 未认证 → 401 JSON 错误体。
	if rec := probe(nil, "devices:read"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("无用户上下文 → %d, want 401", rec.Code)
	}
	// 缺权限 → 403 且错误体点名缺失权限（便于前端提示）。
	rec := probe(&UserContext{UserID: 1, Username: "op", Permissions: Perms{"alerts:read"}}, "devices:manage")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("缺权限 → %d, want 403", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("403 Content-Type = %q, want application/json", ct)
	}
	if !strings.Contains(rec.Body.String(), "devices:manage") {
		t.Fatalf("403 body 应含缺失权限点名: %q", rec.Body.String())
	}
	// 持有权限 → 放行。
	if rec = probe(&UserContext{UserID: 1, Permissions: Perms{"devices:manage"}}, "devices:manage"); rec.Code != http.StatusOK {
		t.Fatalf("有权限应放行: %d", rec.Code)
	}
	// 通配权限 → 放行。
	if rec = probe(&UserContext{UserID: 1, Permissions: Perms{"*"}}, "devices:manage"); rec.Code != http.StatusOK {
		t.Fatalf("通配权限应放行: %d", rec.Code)
	}
}
