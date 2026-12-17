// Package authz 实现功能层权限（RBAC）：权限点注册表、集合判定与
// HTTP 中间件构造。数据面权限（设备组 scope）由存储/查询层另行过滤。
//
// 设计参考 Zabbix 6.0 用户角色（Role → API methods / UI sections）与
// Grafana Basic Roles：权限点为 "resource:action" 编码字符串，集中注册；
// 新增功能 = 注册新权限点 + 路由挂载，框架零改动。
package authz

import (
	"context"
	"net/http"
)

// Permission 是一个权限点的注册元数据。
type Permission struct {
	Key    string // "devices:read"
	Module string // 所属模块（导航分组/文档）
	Desc   string // 中文描述
}

// registry 是全部权限点的集中注册表（新增功能在此追加）。
var registry = []Permission{
	{Key: "devices:read", Module: "devices", Desc: "查看设备与监控数据"},
	{Key: "devices:manage", Module: "devices", Desc: "设备的增删改、连通性测试、导入导出"},
	{Key: "templates:read", Module: "templates", Desc: "查看采集模板与触发器"},
	{Key: "templates:manage", Module: "templates", Desc: "采集模板与触发器的增删改"},
	{Key: "alerts:read", Module: "alerts", Desc: "查看告警规则、事件、渠道与动作"},
	{Key: "alerts:manage", Module: "alerts", Desc: "告警规则/渠道/动作的增删改、测试发送、事件关闭"},
	{Key: "reports:send", Module: "reports", Desc: "报表预览与发送"},
	{Key: "agents:read", Module: "agents", Desc: "查看 Agent 列表与状态"},
	{Key: "agents:manage", Module: "agents", Desc: "Agent 注册/删除/令牌轮换/主机监控开关"},
	{Key: "groups:read", Module: "groups", Desc: "查看设备分组"},
	{Key: "groups:manage", Module: "groups", Desc: "设备分组的增删改"},
	{Key: "macros:read", Module: "macros", Desc: "查看全局宏与正则"},
	{Key: "macros:manage", Module: "macros", Desc: "全局宏与正则的增删改"},
	{Key: "discovery:manage", Module: "discovery", Desc: "网段发现与发现设备导入"},
	{Key: "settings:manage", Module: "system", Desc: "系统设置（保留策略等）"},
	{Key: "users:manage", Module: "system", Desc: "用户与角色管理"},
	{Key: "logs:read", Module: "system", Desc: "查看操作/Agent/通知日志"},
	{Key: "topology:read", Module: "topology", Desc: "查看网络拓扑"},
	{Key: "topology:manage", Module: "topology", Desc: "拓扑连接的编辑"},
}

// All 返回注册表（角色编辑 UI 与文档来源）。
func All() []Permission {
	out := make([]Permission, len(registry))
	copy(out, registry)
	return out
}

// IsValidKey 报告 key 是否为已注册的权限点。
func IsValidKey(key string) bool {
	for _, p := range registry {
		if p.Key == key {
			return true
		}
	}
	return false
}

// Perms 是一个用户的权限点集合（来自角色 permissions jsonb）。
type Perms []string

// Has 判定权限：含通配 "*" 直接通过；否则精确匹配权限点。
func (p Perms) Has(key string) bool {
	for _, k := range p {
		if k == "*" || k == key {
			return true
		}
	}
	return false
}

// UserContext 是 requireAuth 注入请求上下文的用户身份与权限。
type UserContext struct {
	UserID      int64
	Username    string
	Role        string
	Permissions Perms
	ScopeMode   string // all | groups（数据面，查询层读取）
	// ScopeGroups 数据面授权的设备组 ID 集合（ScopeMode=groups 时生效；NULL 组=未分组，以 0 表示）。
	ScopeGroups []int64
	// ScopeDeviceIDs 数据面解析后的可见设备 ID 白名单（ScopeMode=groups 时由存储层计算；
	// nil=全部可见；非 nil 时查询层按此白名单过滤——数据面过滤的唯一事实来源）。
	ScopeDeviceIDs []int64
}

type ctxKey struct{}

// FromContext 取出用户上下文（requireAuth 之后可用）。
func FromContext(ctx context.Context) (UserContext, bool) {
	u, ok := ctx.Value(ctxKey{}).(UserContext)
	return u, ok
}

// withContext 注入用户上下文。
func WithContext(ctx context.Context, u UserContext) context.Context {
	return context.WithValue(ctx, ctxKey{}, u)
}

// RequirePerm 构造要求指定权限点的中间件（挂在 requireAuth 之后）。
// 无权限返回 403 并带权限点说明。
func RequirePerm(key string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			u, ok := FromContext(r.Context())
			if !ok {
				http.Error(w, `{"error":"authentication required"}`, http.StatusUnauthorized)
				return
			}
			if !u.Permissions.Has(key) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":"forbidden: missing permission ` + key + `"}`))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
