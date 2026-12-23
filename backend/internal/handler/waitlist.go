package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/senddock/senddock/internal/cache"
	"github.com/senddock/senddock/internal/service"
)

const (
	waitlistRateLimit  = 30
	waitlistRateWindow = time.Minute
)

type WaitlistHandler struct {
	subscriberService *service.SubscriberService
	emailService      *service.EmailService
	Limiter           *cache.Redis
}

func NewWaitlistHandler(subscriberService *service.SubscriberService, emailService *service.EmailService) *WaitlistHandler {
	return &WaitlistHandler{
		subscriberService: subscriberService,
		emailService:      emailService,
	}
}

type waitlistJoinRequest struct {
	Email      string `json:"email"`
	TemplateID string `json:"template_id"`
}

func (h *WaitlistHandler) Join(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")

	if r.Method == "OPTIONS" {
		w.WriteHeader(http.StatusOK)
		return
	}

	projectID := r.PathValue("id")
	if _, err := uuid.Parse(projectID); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(errorResponse{Error: "invalid project id"})
		return
	}

	if h.Limiter != nil {
		if count, err := h.Limiter.Increment(r.Context(), "rl:waitlist:"+projectID, waitlistRateWindow); err == nil && count > waitlistRateLimit {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			json.NewEncoder(w).Encode(errorResponse{Error: "rate limit exceeded"})
			return
		}
	}

	var req waitlistJoinRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(errorResponse{Error: "invalid request body"})
		return
	}

	req.Email = strings.TrimSpace(req.Email)
	if req.Email == "" || !isValidEmail(req.Email) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(errorResponse{Error: "valid email is required"})
		return
	}

	_, err := h.subscriberService.Create(r.Context(), projectID, req.Email, "", "pending", nil, nil)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		if errors.Is(err, service.ErrQuotaExceeded) {
			w.WriteHeader(http.StatusPaymentRequired)
			json.NewEncoder(w).Encode(errorResponse{Error: err.Error()})
			return
		}
		var pqErr *pq.Error
		if errors.As(err, &pqErr) && pqErr.Code == "23503" {
			w.WriteHeader(http.StatusNotFound)
			json.NewEncoder(w).Encode(errorResponse{Error: "project not found"})
			return
		}
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(errorResponse{Error: "already on the waitlist"})
		return
	}

	if req.TemplateID != "" {
		go func() {
			err := h.emailService.SendWithTemplate(
				service.WithSystemContext(context.Background()),
				projectID,
				req.TemplateID,
				req.Email,
				"",
				map[string]string{"email": req.Email},
				nil,
			)
			if err != nil {
				slog.Error("waitlist confirmation email failed", "email", req.Email, "error", err)
			}
		}()
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"message": "joined"})
}
