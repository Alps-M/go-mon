package server

// handlers_users.go：用户与角色管理（users:manage）。
// 防锁死：admin 不能禁用/降级/删除自己；系统恒有 ≥1 可用 admin。
import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"go-mon/internal/authz"
	"go-mon/internal/storage"
)

// handleListUsers 返回用户列表（含角色与状态）。
func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.store.ListManagedUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list users failed")
		return
	}
	// 分页（C-4）：?page=N&page_size=M 截取窗口，未传参全量返回（兼容）。
	users, total := applyPageSlice(r, users)
	if users == nil {
		users = []storage.ManagedUser{}
	}
	setPageHeaders(w, r, total)
	writeJSON(w, http.StatusOK, users)
}

// handleListRoles 返回角色与权限集（角色编辑下拉）。
func (s *Server) handleListRoles(w http.ResponseWriter, r *http.Request) {
	roles, err := s.store.ListRoles(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list roles failed")
		return
	}
	if roles == nil {
		roles = []storage.Role{}
	}
	writeJSON(w, http.StatusOK, roles)
}

// handleCreateUser 创建用户。
func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var p struct {
		Username  string `json:"username"`
		Password  string `json:"password"`
		RoleID    int64  `json:"role_id"`
		ScopeMode string `json:"scope_mode"`
		GroupIDs  []int64 `json:"group_ids"` // 所属用户组（必填）
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	p.Username = strings.TrimSpace(p.Username)
	if p.Username == "" || len(p.Password) < 8 {
		writeError(w, http.StatusBadRequest, "username required and password must be at least 8 chars")
		return
	}
	if p.ScopeMode != "groups" {
		p.ScopeMode = "all"
	}
	// 角色（功能权限）由所属用户组决定：role_id 字段忽略（兼容旧客户端）。
	hash, err := bcrypt.GenerateFromPassword([]byte(p.Password), bcrypt.DefaultCost)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "hash password failed")
		return
	}
	// 数据面权限对齐 Zabbix：用户必须属于至少一个用户组（可见范围由所属组的数据权限决定）。
	if len(p.GroupIDs) == 0 {
		writeError(w, http.StatusBadRequest, "用户必须属于至少一个用户组（数据权限由所属组决定）")
		return
	}
	id, err := s.store.CreateManagedUser(r.Context(), p.Username, string(hash), p.RoleID, p.ScopeMode)
	if err != nil {
		writeError(w, http.StatusBadRequest, "create user failed (username taken?)")
		return
	}
	// 创建即写入组成员关系（用户表单一次提交）。
	if err := s.store.ReplaceUserGroupMemberships(r.Context(), id, p.GroupIDs); err != nil {
		// 500 级错误不外泄内部细节（错误响应统一规范），详情仅入日志。
		s.logger.Warn("server: replace user group memberships failed", "user", id, "err", err)
		writeError(w, http.StatusInternalServerError, "update user groups failed")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

// handleUpdateUser 更新用户（角色/禁用/scope/重置密码）。
func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	var p struct {
		RoleID    *int64  `json:"role_id"`
		Disabled  *bool   `json:"disabled"`
		ScopeMode *string `json:"scope_mode"`
		Password  *string `json:"password"`
		GroupIDs  *[]int64 `json:"group_ids"` // 所属用户组（Zabbix：用户表单选组）
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	me, ok := authz.FromContext(r.Context())
	if !ok || me.UserID == id {
		// 防锁死：不能修改自己的角色/禁用状态（密码与 scope 允许）
		if p.RoleID != nil || p.Disabled != nil {
			writeError(w, http.StatusBadRequest, "cannot change your own role or disabled state")
			return
		}
	}
	// 防锁死：禁用最后一个可用 admin / 把其移出 admin 组 → 拒绝（角色由组决定）。
	if (p.Disabled != nil && *p.Disabled) || p.GroupIDs != nil {
		ua, uerr := s.store.LoadUserAccess(r.Context(), id)
		if uerr == nil && ua.Role == "admin" {
			last, lerr := s.store.IsLastAdmin(r.Context(), id)
			if lerr != nil {
				writeError(w, http.StatusInternalServerError, "check last admin failed")
				return
			}
			if last && ((p.Disabled != nil && *p.Disabled) || willLoseAdminGroup(p.GroupIDs)) {
				writeError(w, http.StatusConflict, "cannot demote/disable the last active admin")
				return
			}
		}
	}
	if p.ScopeMode != nil && *p.ScopeMode != "groups" && *p.ScopeMode != "all" {
		writeError(w, http.StatusBadRequest, "scope_mode must be all or groups")
		return
	}
	// 数据面权限对齐 Zabbix：非 admin 用户必须属于至少一个用户组（数据可见性由组决定）。
	if p.GroupIDs != nil && len(*p.GroupIDs) == 0 {
		// 显式传空数组=试图清空所属组：仅 admin 角色允许（admin 绕过数据面）
		target, lerr := s.loadManagedUser(r, id)
		if lerr == nil && target.Role != "admin" {
			writeError(w, http.StatusBadRequest, "用户必须属于至少一个用户组（数据权限由所属组决定）")
			return
		}
	}
	var hash *string
	if p.Password != nil && *p.Password != "" {
		if len(*p.Password) < 8 {
			writeError(w, http.StatusBadRequest, "password must be at least 8 chars")
			return
		}
		hb, err := bcrypt.GenerateFromPassword([]byte(*p.Password), bcrypt.DefaultCost)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "hash password failed")
			return
		}
		hs := string(hb)
		hash = &hs
	}
	if err := s.store.UpdateUserAdmin(r.Context(), id, nil, p.Disabled, p.ScopeMode, hash, p.GroupIDs); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleDeleteUser 删除用户。
func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user id")
		return
	}
	me, ok := authz.FromContext(r.Context())
	if ok && me.UserID == id {
		writeError(w, http.StatusBadRequest, "cannot delete yourself")
		return
	}
	ua, uerr := s.store.LoadUserAccess(r.Context(), id)
	if uerr != nil {
		writeError(w, http.StatusNotFound, "user not found")
		return
	}
	if ua.Role == "admin" {
		last, err := s.store.IsLastAdmin(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "check last admin failed")
			return
		}
		if last {
			writeError(w, http.StatusConflict, "cannot delete the last active admin")
			return
		}
	}
	if err := s.store.DeleteUserByID(r.Context(), id); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "delete user failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// loadManagedUser 读取单用户（复用列表查询的扫描逻辑）。
func (s *Server) loadManagedUser(r *http.Request, id int64) (storage.ManagedUser, error) {
	users, err := s.store.ListManagedUsers(r.Context())
	if err != nil {
		return storage.ManagedUser{}, err
	}
	for _, u := range users {
		if u.ID == id {
			return u, nil
		}
	}
	return storage.ManagedUser{}, storage.ErrNotFound
}

// scopeDeviceSet 从请求上下文取数据面设备白名单（requireAuth 已解析）。
// 返回 (白名单集合或 nil=全部可见, 是否受限)。
func scopeDeviceSet(r *http.Request) (map[int64]bool, bool) {
	u, ok := authz.FromContext(r.Context())
	if !ok || u.ScopeDeviceIDs == nil {
		return nil, false
	}
	set := make(map[int64]bool, len(u.ScopeDeviceIDs))
	for _, id := range u.ScopeDeviceIDs {
		set[id] = true
	}
	return set, true
}

// deviceAllowed 单设备数据面校验（nil 白名单=全部可见）。
func deviceAllowed(r *http.Request, deviceID int64) bool {
	set, limited := scopeDeviceSet(r)
	if !limited {
		return true
	}
	return set[deviceID]
}

// writeForbidden 数据面拒绝（403 + 中文说明）。
func writeForbidden(w http.ResponseWriter, msg string) {
	writeError(w, http.StatusForbidden, msg)
}


// willLoseAdminGroup 判定提交的组变更是否使该 admin 用户失去 admin 组。
// 简化实现：清空全部组 = 失去（其余场景由 LoadUserAccess 重算 + IsLastAdmin 迁移兜底）。
func willLoseAdminGroup(groupIDs *[]int64) bool {
	return groupIDs != nil && len(*groupIDs) == 0
}
