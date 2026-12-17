package server

// handlers_datascope.go：用户组与数据面授权 API（users:manage）。
import (
	"net/http"
	"strconv"
	"strings"

	"go-mon/internal/storage"
)

// handleListUserGroups 返回全部用户组（含成员数）。
func (s *Server) handleListUserGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := s.store.ListUserGroups(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list user groups failed")
		return
	}
	if groups == nil {
		groups = []storage.UserGroup{}
	}
	writeJSON(w, http.StatusOK, groups)
}

// handleCreateUserGroup 创建用户组。
func (s *Server) handleCreateUserGroup(w http.ResponseWriter, r *http.Request) {
	var p struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		RoleID      int64  `json:"role_id"` // 组角色（组内用户的功能权限）
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if _, rerr := s.store.GetRoleByID(r.Context(), p.RoleID); rerr != nil {
		writeError(w, http.StatusBadRequest, "invalid role")
		return
	}
	id, err := s.store.CreateUserGroup(r.Context(), p.Name, strings.TrimSpace(p.Description), p.RoleID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "create user group failed (name taken?)")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

// handleUpdateUserGroup 更新用户组。
func (s *Server) handleUpdateUserGroup(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user group id")
		return
	}
	var p struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		RoleID      *int64 `json:"role_id"` // nil=不改
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if p.RoleID != nil {
		if _, rerr := s.store.GetRoleByID(r.Context(), *p.RoleID); rerr != nil {
			writeError(w, http.StatusBadRequest, "invalid role")
			return
		}
	}
	if err := s.store.UpdateUserGroup(r.Context(), id, p.Name, strings.TrimSpace(p.Description), p.RoleID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleDeleteUserGroup 删除用户组（成员/授权明细级联）。
func (s *Server) handleDeleteUserGroup(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user group id")
		return
	}
	if err := s.store.DeleteUserGroup(r.Context(), id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleGetUserGroupMembers 返回组成员 ID 列表。
func (s *Server) handleGetUserGroupMembers(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user group id")
		return
	}
	members, err := s.store.ListUserGroupMembers(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list members failed")
		return
	}
	if members == nil {
		members = []int64{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"user_ids": members})
}

// handleSetUserGroupMembers 整批替换组成员。
func (s *Server) handleSetUserGroupMembers(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid user group id")
		return
	}
	var p struct {
		UserIDs []int64 `json:"user_ids"`
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := s.store.SetUserGroupMembers(r.Context(), id, p.UserIDs); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleListDataPerms 返回某主体的授权明细。
// query: principal_type=user|usergroup, principal_id=<id>
func (s *Server) handleListDataPerms(w http.ResponseWriter, r *http.Request) {
	pt := r.URL.Query().Get("principal_type")
	pid, err := strconv.ParseInt(r.URL.Query().Get("principal_id"), 10, 64)
	if err != nil || (pt != "user" && pt != "usergroup") {
		writeError(w, http.StatusBadRequest, "invalid principal_type/principal_id")
		return
	}
	perms, err := s.store.ListDataPerms(r.Context(), pt, pid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list data perms failed")
		return
	}
	if perms == nil {
		perms = []storage.DataPerm{}
	}
	writeJSON(w, http.StatusOK, perms)
}

// handleSetDataPerms 整批替换某主体的授权明细。
// body: { principal_type, principal_id, perms: [{resource_type, resource_id, mode}] }
func (s *Server) handleSetDataPerms(w http.ResponseWriter, r *http.Request) {
	var p struct {
		PrincipalType string            `json:"principal_type"`
		PrincipalID   int64             `json:"principal_id"`
		Perms         []storage.DataPerm `json:"perms"`
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if p.PrincipalType != "user" && p.PrincipalType != "usergroup" {
		writeError(w, http.StatusBadRequest, "principal_type must be user or usergroup")
		return
	}
	// mode 校验
	for _, perm := range p.Perms {
		if perm.Mode != storage.DataModeRead && perm.Mode != storage.DataModeRW && perm.Mode != storage.DataModeDeny {
			writeError(w, http.StatusBadRequest, "mode must be read, rw or deny")
			return
		}
		if perm.ResourceType != "device_group" && perm.ResourceType != "device" {
			writeError(w, http.StatusBadRequest, "resource_type must be device_group or device")
			return
		}
	}
	if err := s.store.SetDataPerms(r.Context(), p.PrincipalType, p.PrincipalID, p.Perms); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
