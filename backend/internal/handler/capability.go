package handler

import (
	"errors"
	"net/http"

	"github.com/senddock/senddock/internal/service"
	"github.com/senddock/senddock/pkg/auth"
)

var capabilityToScope = map[service.Capability]string{
	service.CapSendTransactional: service.ScopeSend,
	service.CapBroadcast:         service.ScopeBroadcast,
	service.CapSubscribersWrite:  service.ScopeSubscribersWrite,
	service.CapTemplatesWrite:    service.ScopeTemplatesWrite,
	service.CapWebhooksWrite:     service.ScopeWebhooksWrite,
	service.CapCampaignsWrite:    service.ScopeCampaignsWrite,
	service.CapSuppressionsWrite: service.ScopeSuppressionsWrite,
}

func apiKeyHasScope(r *http.Request, needed string) bool {
	scopes, _ := r.Context().Value(auth.APIKeyScopesKey).([]string)
	for _, s := range scopes {
		if s == needed {
			return true
		}
	}
	return false
}

func requireCap(w http.ResponseWriter, r *http.Request, projects *service.ProjectService, cap service.Capability) (string, string, bool) {
	scope := capabilityToScope[cap]
	return requireCapWithScope(w, r, projects, cap, scope)
}

func requireCapWithScope(w http.ResponseWriter, r *http.Request, projects *service.ProjectService, cap service.Capability, apiScope string) (string, string, bool) {
	if pid, ok := r.Context().Value(auth.ProjectIDKey).(string); ok {
		if apiScope == "" {
			writeJSONError(w, http.StatusForbidden, "this action is not permitted with an API key")
			return "", "", false
		}
		if !apiKeyHasScope(r, apiScope) {
			writeJSONError(w, http.StatusForbidden, "this key lacks the "+apiScope+" scope")
			return "", "", false
		}
		return pid, "", true
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	projectID := r.PathValue("id")
	if userID == "" {
		writeJSONError(w, http.StatusUnauthorized, "missing user")
		return "", "", false
	}
	if err := projects.RequireCapability(r.Context(), projectID, userID, string(cap)); err != nil {
		switch {
		case errors.Is(err, service.ErrCapabilityForbidden):
			writeJSONError(w, http.StatusForbidden, "your role does not allow this action")
		default:
			writeJSONError(w, http.StatusNotFound, "project not found")
		}
		return "", "", false
	}
	return projectID, userID, true
}

func requireReadScope(w http.ResponseWriter, r *http.Request, projects *service.ProjectService, scopes ...string) (string, bool) {
	if pid, ok := r.Context().Value(auth.ProjectIDKey).(string); ok {
		for _, sc := range scopes {
			if apiKeyHasScope(r, sc) {
				return pid, true
			}
		}
		primary := ""
		if len(scopes) > 0 {
			primary = scopes[0]
		}
		writeJSONError(w, http.StatusForbidden, "this key lacks the "+primary+" scope")
		return "", false
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	projectID := r.PathValue("id")
	if userID == "" {
		writeJSONError(w, http.StatusUnauthorized, "missing user")
		return "", false
	}
	if _, err := projects.GetByID(r.Context(), projectID, userID); err != nil {
		writeJSONError(w, http.StatusNotFound, "project not found")
		return "", false
	}
	return projectID, true
}
