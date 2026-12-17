package server

import (
	"net/http"
	"strconv"

	"go-mon/internal/domain"
)

// handleListGroups 返回设备分组列表。
func (s *Server) handleListGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := s.store.ListDeviceGroups(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list groups failed")
		return
	}
	if groups == nil {
		groups = []domain.DeviceGroup{}
	}
	writeJSON(w, http.StatusOK, groups)
}

// handleCreateGroup 创建设备分组。
func (s *Server) handleCreateGroup(w http.ResponseWriter, r *http.Request) {
	var p struct {
		Name string `json:"name"`
	}
	if err := jsonDecode(r, &p); err != nil || p.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	id, err := s.store.CreateDeviceGroup(r.Context(), p.Name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "create group failed")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

// handleDeleteGroup 删除空分组；组内仍有设备时返回 409。
func (s *Server) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid group id")
		return
	}
	if err := s.store.DeleteDeviceGroup(r.Context(), id); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleUpdateGroup 重命名分组。
func (s *Server) handleUpdateGroup(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid group id")
		return
	}
	var p struct {
		Name string `json:"name"`
	}
	if err := jsonDecode(r, &p); err != nil || p.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if err := s.store.UpdateDeviceGroup(r.Context(), id, p.Name); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
