package server

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"go-mon/internal/domain"
	"go-mon/internal/storage"
	"go-mon/internal/template"
)

// cardTemplatePayload 是创建/更新卡片模板的请求体。
type cardTemplatePayload struct {
	Name        string           `json:"name"`
	TemplateIDs []int64          `json:"template_ids"`
	Cards       []domain.CardDef `json:"cards"`
}

// handleListCardTemplates 返回全部卡片模板。
func (s *Server) handleListCardTemplates(w http.ResponseWriter, r *http.Request) {
	templates, err := s.store.ListCardTemplates(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list card templates failed")
		return
	}
	if templates == nil {
		templates = []domain.CardTemplate{}
	}
	writeJSON(w, http.StatusOK, templates)
}

// handleCreateCardTemplate 创建卡片模板（cards 结构校验）。
func (s *Server) handleCreateCardTemplate(w http.ResponseWriter, r *http.Request) {
	var p cardTemplatePayload
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if p.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if err := template.ValidateCardDefs(p.Cards); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	id, err := s.store.CreateCardTemplate(r.Context(), p.Name, p.TemplateIDs, p.Cards)
	if err != nil {
		slog.Error("create card template failed", "err", err)
		writeError(w, http.StatusInternalServerError, "create card template failed")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

// handleUpdateCardTemplate 更新卡片模板。
func (s *Server) handleUpdateCardTemplate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid card template id")
		return
	}
	var p cardTemplatePayload
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if p.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	if err := template.ValidateCardDefs(p.Cards); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	err = s.store.UpdateCardTemplate(r.Context(), id, p.Name, p.TemplateIDs, p.Cards)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, "card template not found")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "update card template failed")
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

// handleDeleteCardTemplate 删除卡片模板；仍被设备挂载时返回 409。
func (s *Server) handleDeleteCardTemplate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid card template id")
		return
	}
	if err := s.store.DeleteCardTemplate(r.Context(), id); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
