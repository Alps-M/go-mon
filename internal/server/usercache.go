package server

// usercache.go：requireAuth 每请求查询的短 TTL 缓存（整改 C-2）。
// LoadUserAccess + ListDevices + ComputeDeviceScope 合计 2-4 次 DB 往返，
// 全部压在每请求路径上；改为按用户 30s TTL 缓存。
//
// 与 E-1（session_epoch）的配合——撤销语义不受缓存影响：
//   - 会话有效性由 validate() 即时比对库中 epoch 决定（epoch 不进缓存）；
//   - UpdateUserAdmin 的任一管理属性变更（含 disabled/角色/密码）都会自增 epoch，
//     旧 token 在 validate 层即被拒，根本走不到缓存层；
//   - 因此本缓存里残留的 disabled/角色快照最多存活 30s，且仅对"撤销后仍持有的
//     有效 epoch"可见——实际不可达。
// 用户组数据权限（scope）变更不涉及 users 表 epoch，快照最多滞后 30s，可接受。
import (
	"sync"
	"time"

	"go-mon/internal/storage"
)

const uaCacheTTL = 30 * time.Second

// cachedAccess 是单个用户的授权快照（ua + 已解析的可见设备 ID 集）。
type cachedAccess struct {
	ua       storage.UserAccess
	scopeIDs []int64 // admin / scope 计算失败时为 nil（=不限或退回默认行为）
	expires  time.Time
}

// userAccessCache 按 userID 缓存授权快照（线程安全）。
type userAccessCache struct {
	mu      sync.Mutex
	entries map[int64]cachedAccess
}

func newUserAccessCache() *userAccessCache {
	return &userAccessCache{entries: map[int64]cachedAccess{}}
}

// get 返回未过期的快照。
func (c *userAccessCache) get(userID int64, now time.Time) (cachedAccess, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[userID]
	if !ok || now.After(e.expires) {
		return cachedAccess{}, false
	}
	return e, true
}

// put 写入快照（覆盖旧值）。
func (c *userAccessCache) put(userID int64, e cachedAccess, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e.expires = now.Add(uaCacheTTL)
	c.entries[userID] = e
}
