package server

// usercache_test.go：requireAuth 授权快照缓存单测（整改 C-2）。
// 覆盖：命中返回完整快照（ua + scopeIDs）、TTL 30s 边界（恰满未过期、
// 超过即失效）、未写入用户未命中、put 覆盖旧值、admin（scopeIDs=nil）
// 快照同样可缓存。
import (
	"testing"
	"time"

	"go-mon/internal/storage"
)

func TestUserAccessCacheHitAndExpiry(t *testing.T) {
	c := newUserAccessCache()
	t0 := time.Unix(1700000000, 0)
	ua := storage.UserAccess{UserID: 7, Username: "op", Role: "operator", ScopeMode: "groups"}
	c.put(7, cachedAccess{ua: ua, scopeIDs: []int64{3, 4}}, t0)

	// 未过期命中：快照完整（含 scopeIDs 解析结果）。
	e, ok := c.get(7, t0.Add(29*time.Second))
	if !ok || e.ua.Username != "op" || e.ua.Role != "operator" || e.ua.ScopeMode != "groups" || len(e.scopeIDs) != 2 {
		t.Fatalf("TTL 内命中不符: ok=%v entry=%+v", ok, e)
	}

	// 边界：恰好 TTL 到点仍命中（实现为 now.After(expires) 严格大于）。
	if _, ok = c.get(7, t0.Add(uaCacheTTL)); !ok {
		t.Fatal("恰好 30s 时应仍命中")
	}

	// 超过 TTL 即失效。
	if _, ok = c.get(7, t0.Add(uaCacheTTL+time.Second)); ok {
		t.Fatal("TTL 过期后不应命中")
	}

	// 未写入的用户未命中。
	if _, ok = c.get(8, t0); ok {
		t.Fatal("未写入的用户不应命中")
	}

	// put 覆盖旧值并重置过期时间。
	c.put(7, cachedAccess{ua: storage.UserAccess{UserID: 7, Username: "op2"}}, t0)
	e, ok = c.get(7, t0.Add(29*time.Second))
	if !ok || e.ua.Username != "op2" || e.scopeIDs != nil {
		t.Fatalf("覆盖后快照不符: ok=%v entry=%+v", ok, e)
	}

	// admin：scopeIDs=nil（=全部可见）的快照同样可缓存命中。
	c.put(9, cachedAccess{ua: storage.UserAccess{UserID: 9, Role: "admin"}}, t0)
	if e, ok = c.get(9, t0.Add(time.Second)); !ok || e.scopeIDs != nil || e.ua.Role != "admin" {
		t.Fatalf("admin 快照不符: ok=%v entry=%+v", ok, e)
	}
}
