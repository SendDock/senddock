package handler

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/senddock/senddock/internal/db"
	"github.com/senddock/senddock/internal/metrics"
	"github.com/senddock/senddock/internal/service"
	"github.com/google/uuid"
)

const bounceWebhookMaxBody = 65536

type BounceWebhookHandler struct {
	queries      *db.Queries
	suppressions *service.SuppressionService
}

func NewBounceWebhookHandler(queries *db.Queries, suppressions *service.SuppressionService) *BounceWebhookHandler {
	return &BounceWebhookHandler{queries: queries, suppressions: suppressions}
}

type genericBouncePayload struct {
	Email  string `json:"email"`
	Reason string `json:"reason"`
	Type   string `json:"type"`
}

type mailgunPayload struct {
	EventData mailgunEventData `json:"event-data"`
}

type mailgunEventData struct {
	Event     string                 `json:"event"`
	Recipient string                 `json:"recipient"`
	Severity  string                 `json:"severity"`
	Reason    string                 `json:"reason"`
	Delivery  map[string]interface{} `json:"delivery-status"`
}

func (h *BounceWebhookHandler) Receive(w http.ResponseWriter, r *http.Request) {
	pid, err := uuid.Parse(r.PathValue("projectId"))
	if err != nil {
		writeBounceError(w, http.StatusBadRequest, "invalid project id")
		return
	}
	tokenStr := r.URL.Query().Get("token")
	tokenUUID, err := uuid.Parse(tokenStr)
	if err != nil {
		writeBounceError(w, http.StatusUnauthorized, "missing or invalid token")
		return
	}

	project, err := h.queries.GetProjectByBounceToken(r.Context(), db.GetProjectByBounceTokenParams{
		ID:          pid,
		BounceToken: tokenUUID,
	})
	if err != nil {
		writeBounceError(w, http.StatusUnauthorized, "invalid project or token")
		return
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, bounceWebhookMaxBody+1))
	if err != nil {
		writeBounceError(w, http.StatusBadRequest, "could not read body")
		return
	}
	if len(bodyBytes) > bounceWebhookMaxBody {
		writeBounceError(w, http.StatusRequestEntityTooLarge, "payload too large")
		return
	}

	entries, isBatch, ok := extractBounces(bodyBytes)
	if !ok {
		writeBounceError(w, http.StatusBadRequest, "could not find email in payload")
		return
	}

	emails := make([]string, 0, len(entries))
	for _, entry := range entries {
		if h.suppressions != nil {
			_, _ = h.suppressions.Add(r.Context(), project.ID, entry.email, service.SuppressionReasonBounce, "webhook ingest: "+entry.reason)
		}

		_ = h.queries.MarkLatestLogBouncedByEmail(r.Context(), db.MarkLatestLogBouncedByEmailParams{
			ProjectID: project.ID,
			ToEmail:   entry.email,
			Error:     sql.NullString{String: "bounce reported via webhook: " + entry.reason, Valid: true},
		})

		metrics.BounceIngest("webhook")
		emails = append(emails, entry.email)
	}

	w.Header().Set("Content-Type", "application/json")
	if isBatch {
		json.NewEncoder(w).Encode(map[string]any{
			"status":   "accepted",
			"accepted": len(emails),
			"emails":   emails,
		})
		return
	}
	json.NewEncoder(w).Encode(map[string]string{"status": "accepted", "email": emails[0]})
}

type bounceEntry struct {
	email  string
	reason string
}

func normalizeGenericBounce(g genericBouncePayload) (bounceEntry, bool) {
	email := strings.ToLower(strings.TrimSpace(g.Email))
	if email == "" {
		return bounceEntry{}, false
	}
	reason := strings.TrimSpace(g.Reason)
	if reason == "" {
		reason = strings.TrimSpace(g.Type)
	}
	if reason == "" {
		reason = "external bounce report"
	}
	return bounceEntry{email: email, reason: reason}, true
}

func extractBounces(body []byte) ([]bounceEntry, bool, bool) {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return nil, false, false
	}

	if strings.HasPrefix(trimmed, "[") {
		var batch []genericBouncePayload
		if err := json.Unmarshal(body, &batch); err != nil {
			return nil, true, false
		}
		entries := make([]bounceEntry, 0, len(batch))
		for _, item := range batch {
			if e, ok := normalizeGenericBounce(item); ok {
				entries = append(entries, e)
			}
		}
		if len(entries) == 0 {
			return nil, true, false
		}
		return entries, true, true
	}

	var generic genericBouncePayload
	if err := json.Unmarshal(body, &generic); err == nil {
		if e, ok := normalizeGenericBounce(generic); ok {
			return []bounceEntry{e}, false, true
		}
	}

	var mg mailgunPayload
	if err := json.Unmarshal(body, &mg); err == nil && mg.EventData.Recipient != "" {
		if mg.EventData.Event != "failed" && mg.EventData.Event != "rejected" {
			return nil, false, false
		}
		reason := mg.EventData.Reason
		if reason == "" {
			reason = "mailgun " + mg.EventData.Event
		}
		if mg.EventData.Severity != "" {
			reason = reason + " (" + mg.EventData.Severity + ")"
		}
		return []bounceEntry{{
			email:  strings.ToLower(strings.TrimSpace(mg.EventData.Recipient)),
			reason: reason,
		}}, false, true
	}

	return nil, false, false
}

func writeBounceError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
