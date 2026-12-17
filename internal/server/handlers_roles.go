package server

// handlers_roles.go：角色的创建/权限集编辑/删除（users:manage）。
// builtin 角色保护：不可删除；权限集可调（对齐 Zabbix 内置角色可编辑权限）。
import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"go-mon/internal/authz"
)

// handleCreateRole 创建自定义角色。
func (s *Server) handleCreateRole(w http.ResponseWriter, r *http.Request) {
	var p struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Permissions []string `json:"permissions"`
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
	perms, err := validatePerms(p.Permissions)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	id, err := s.store.CreateRole(r.Context(), p.Name, strings.TrimSpace(p.Description), perms)
	if err != nil {
		writeError(w, http.StatusBadRequest, "create role failed (name taken?)")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

// handleUpdateRole 更新角色（描述 + 权限集；builtin 角色权限集可调）。
func (s *Server) handleUpdateRole(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid role id")
		return
	}
	var p struct {
		Description string   `json:"description"`
		Permissions []string `json:"permissions"`
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	role, err := s.store.GetRoleByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "role not found")
		return
	}
	perms, err := validatePerms(p.Permissions)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.UpdateRole(r.Context(), id, strings.TrimSpace(p.Description), perms); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// 权限变更即时生效：引用该角色的用户下一请求重新加载（无缓存），无需踢会话。
	_ = role
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleDeleteRole 删除自定义角色（引用用户回退 viewer）。
func (s *Server) handleDeleteRole(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid role id")
		return
	}
	role, err := s.store.GetRoleByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "role not found")
		return
	}
	if role.Builtin {
		writeError(w, http.StatusConflict, "builtin role cannot be deleted")
		return
	}
	if err := s.store.DeleteRole(r.Context(), id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// validatePerms 校验权限点合法性（未注册的 key 拒绝）。
func validatePerms(list []string) (authz.Perms, error) {
	out := make(authz.Perms, 0, len(list))
	seen := map[string]bool{}
	for _, k := range list {
		k = strings.TrimSpace(k)
		if k == "" || seen[k] {
			continue
		}
		if k != "*" && !authz.IsValidKey(k) {
			return nil, errors.New("未知权限点: " + k)
		}
		seen[k] = true
		out = append(out, k)
	}
	return out, nil
}
