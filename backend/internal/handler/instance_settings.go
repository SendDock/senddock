package handler

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/senddock/senddock/internal/db"
	"github.com/senddock/senddock/internal/service"
	"github.com/senddock/senddock/internal/settings"
	"github.com/senddock/senddock/pkg/auth"
)

type InstanceSettingsHandler struct {
	queries  *db.Queries
	provider *settings.Provider
	Audit    *service.AuditService
	IsCloud  bool
}

func NewInstanceSettingsHandler(queries *db.Queries, provider *settings.Provider) *InstanceSettingsHandler {
	return &InstanceSettingsHandler{queries: queries, provider: provider}
}

type instanceSettingsResponse struct {
	PublicURL                 string `json:"public_url"`
	SessionIdleTimeoutMinutes int    `json:"session_idle_timeout_minutes"`
	AllowPrivateDestinations  bool   `json:"allow_private_destinations"`
}

type updateInstanceSettingsRequest struct {
	PublicURL                 *string `json:"public_url"`
	SessionIdleTimeoutMinutes *int    `json:"session_idle_timeout_minutes"`
	AllowPrivateDestinations  *bool   `json:"allow_private_destinations"`
}

func (h *InstanceSettingsHandler) requireOwner(r *http.Request) (string, bool) {
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if !IsWorkspaceOwner(r.Context(), h.queries, userID) {
		return "", false
	}
	return userID, true
}

func (h *InstanceSettingsHandler) Get(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireOwner(r); !ok {
		writeJSON(w, http.StatusForbidden, errorResponse{Error: "only a workspace owner can view instance settings"})
		return
	}

	current := h.provider.Current()
	allowPrivate := !h.IsCloud && current.AllowPrivateDestinations
	writeJSON(w, http.StatusOK, instanceSettingsResponse{
		PublicURL:                 current.PublicURL,
		SessionIdleTimeoutMinutes: current.SessionIdleTimeoutMinutes,
		AllowPrivateDestinations:  allowPrivate,
	})
}

func (h *InstanceSettingsHandler) Update(w http.ResponseWriter, r *http.Request) {
	userID, ok := h.requireOwner(r)
	if !ok {
		writeJSON(w, http.StatusForbidden, errorResponse{Error: "only a workspace owner can change instance settings"})
		return
	}

	var req updateInstanceSettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "invalid request body"})
		return
	}

	prev := h.provider.Current()
	next := prev
	if req.PublicURL != nil {
		next.PublicURL = *req.PublicURL
	}
	if req.SessionIdleTimeoutMinutes != nil {
		next.SessionIdleTimeoutMinutes = *req.SessionIdleTimeoutMinutes
	}
	if req.AllowPrivateDestinations != nil {
		if h.IsCloud && *req.AllowPrivateDestinations {
			writeJSON(w, http.StatusForbidden, errorResponse{Error: "allowing private destinations is not available in Cloud mode"})
			return
		}
		next.AllowPrivateDestinations = *req.AllowPrivateDestinations
	}
	if h.IsCloud {
		next.AllowPrivateDestinations = false
	}

	updated, err := h.provider.Update(r.Context(), next)
	if err != nil {
		if errors.Is(err, settings.ErrInvalidIdleTimeout) || errors.Is(err, settings.ErrInvalidPublicURL) {
			writeJSON(w, http.StatusBadRequest, errorResponse{Error: err.Error()})
			return
		}
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "could not save instance settings"})
		return
	}

	if h.Audit != nil {
		h.Audit.LogFromRequest(r, "", userID, "instance.settings.updated", "instance", "settings", map[string]any{
			"public_url":                   updated.PublicURL,
			"session_idle_timeout_minutes": updated.SessionIdleTimeoutMinutes,
			"allow_private_destinations":   updated.AllowPrivateDestinations,
		})
		if prev.AllowPrivateDestinations != updated.AllowPrivateDestinations {
			h.Audit.LogFromRequest(r, "", userID, "instance.private_destinations.toggled", "instance", "settings", map[string]any{
				"previous": prev.AllowPrivateDestinations,
				"enabled":  updated.AllowPrivateDestinations,
			})
		}
	}

	writeJSON(w, http.StatusOK, instanceSettingsResponse{
		PublicURL:                 updated.PublicURL,
		SessionIdleTimeoutMinutes: updated.SessionIdleTimeoutMinutes,
		AllowPrivateDestinations:  !h.IsCloud && updated.AllowPrivateDestinations,
	})
}
