package app

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/senddock/senddock/internal/analytics"
	"github.com/senddock/senddock/internal/handler"
	"github.com/senddock/senddock/internal/service"
	"github.com/senddock/senddock/pkg/auth"
)

func (a *App) registerCoreRoutes(emailService *service.EmailService) {
	cfg := a.cfg
	queries := a.queries

	authService := service.NewAuthService(queries, a.conn, cfg.JWTSecret)
	authHandler := handler.NewAuthHandler(authService)
	if a.cache != nil {
		authHandler.SetLoginLimiter(a.cache)
	}
	if sysMailer := service.NewSystemSMTPMailer(service.SystemSMTPConfig{
		Host:     cfg.SystemSMTPHost,
		Port:     cfg.SystemSMTPPort,
		User:     cfg.SystemSMTPUser,
		Password: cfg.SystemSMTPPassword,
		From:     cfg.SystemSMTPFrom,
	}); sysMailer != nil {
		authHandler.SetPasswordReset(sysMailer, a.corsOrigin)
	}
	a.authHandler = authHandler

	projectService := service.NewProjectService(queries, cfg.JWTSecret)
	projectService.SetKeyring(a.keyring)
	a.projects = projectService
	projectHandler := handler.NewProjectHandler(projectService)

	workspaceService := service.NewWorkspaceService(queries, a.conn)
	a.workspaces = workspaceService
	workspaceHandler := handler.NewWorkspaceHandler(workspaceService, projectService)

	emailValidator := service.NewEmailValidator()
	fieldService := service.NewFieldDefinitionService(queries)
	subscriberService := service.NewSubscriberService(queries, a.webhooks, emailValidator, a.suppressions)
	subscriberService.SetFieldService(fieldService)
	a.subscribers = subscriberService
	suppressionHandler := handler.NewSuppressionHandler(a.suppressions, projectService)
	subscriberHandler := handler.NewSubscriberHandler(subscriberService, projectService)
	fieldHandler := handler.NewFieldDefinitionHandler(fieldService, projectService)
	instanceSettingsHandler := handler.NewInstanceSettingsHandler(queries, a.settings)

	segmentService := service.NewSegmentService(queries, a.conn)
	emailService.SetSegmentService(segmentService)
	segmentHandler := handler.NewSegmentHandler(segmentService, projectService)
	newsletterService := service.NewNewsletterService(queries)
	newsletterHandler := handler.NewNewsletterHandler(newsletterService, projectService)

	webhookService := service.NewWebhookService(queries)
	webhookHandler := handler.NewWebhookHandler(webhookService, projectService)

	templateService := service.NewTemplateService(queries)
	templateLibraryService := service.NewTemplateLibraryService(cfg.TemplateLibraryURL, a.cache)
	templateHandler := handler.NewTemplateHandler(templateService, projectService, templateLibraryService)

	apiKeyService := service.NewAPIKeyService(queries)
	apiKeyHandler := handler.NewAPIKeyHandler(apiKeyService, projectService)

	emailHandler := handler.NewEmailHandler(emailService, projectService, a.cache)

	campaignService := service.NewCampaignService(queries)
	campaignHandler := handler.NewCampaignHandler(campaignService, projectService, a.worker, a.settings)

	trackingHandler := handler.NewTrackingHandler(queries, emailService, a.webhooks)

	projectHandler.Audit = a.audit
	projectHandler.Guard = a.guard
	subscriberHandler.Audit = a.audit
	fieldHandler.Audit = a.audit
	instanceSettingsHandler.Audit = a.audit
	instanceSettingsHandler.IsCloud = cfg.IsCloud
	segmentHandler.Audit = a.audit
	newsletterHandler.Audit = a.audit
	subscriberHandler.Newsletters = newsletterService
	webhookHandler.Audit = a.audit
	webhookHandler.Guard = a.guard
	apiKeyHandler.Audit = a.audit
	emailHandler.Audit = a.audit
	suppressionHandler.Audit = a.audit
	workspaceHandler.Audit = a.audit
	workspaceHandler.Queries = queries
	workspaceHandler.RequireOwnerToCreate = cfg.IsSelfHosted()

	releaseService := service.NewReleaseService(a.cache, cfg.DeploymentModeName())
	releaseHandler := handler.NewReleaseHandler(releaseService)

	waitlistHandler := handler.NewWaitlistHandler(subscriberService, emailService)
	waitlistHandler.Limiter = a.cache
	setupHandler := handler.NewSetupHandler(queries, authService, cfg, a.settings)

	authMW := a.authMiddleware
	eitherAuth := a.eitherAuth

	a.handleFunc("GET /.well-known/security.txt", serveSecurityTxt)
	a.handleFunc("GET /security.txt", serveSecurityTxt)
	a.handleFunc("GET /api/v1/setup/status", setupHandler.Status)
	a.handleFunc("POST /api/v1/setup", setupHandler.Setup)

	a.handle("GET /api/v1/me", authMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userID := r.Context().Value(auth.UserIDKey).(string)
		w.Header().Set("Content-Type", "application/json")

		uid, err := uuid.Parse(userID)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid user id"})
			return
		}
		user, err := a.queries.GetUserById(r.Context(), uid)
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			json.NewEncoder(w).Encode(map[string]string{"error": "user not found"})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"user_id":      userID,
			"email":        user.Email,
			"name":         user.Name,
			"plan":         user.Plan,
			"created_at":   user.CreatedAt,
			"totp_enabled": user.TotpEnabled,
		})
	})))

	a.handle("POST /api/v1/me/password", authMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userID := r.Context().Value(auth.UserIDKey).(string)
		w.Header().Set("Content-Type", "application/json")

		uid, err := uuid.Parse(userID)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid user id"})
			return
		}

		var req struct {
			CurrentPassword string `json:"current_password"`
			NewPassword     string `json:"new_password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid request body"})
			return
		}
		if req.CurrentPassword == "" || req.NewPassword == "" {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "current_password and new_password are required"})
			return
		}

		if err := authService.ChangePassword(r.Context(), uid, req.CurrentPassword, req.NewPassword); err != nil {
			status := http.StatusBadRequest
			if err.Error() == "current password is incorrect" {
				status = http.StatusUnauthorized
			}
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}

		json.NewEncoder(w).Encode(map[string]string{"message": "password updated"})
	})))

	a.handle("POST /api/v1/me/2fa/setup", authMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		uid, err := uuid.Parse(r.Context().Value(auth.UserIDKey).(string))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid user id"})
			return
		}
		setup, err := authService.SetupTOTP(r.Context(), uid)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"secret":         setup.Secret,
			"otpauth_url":    setup.OtpauthURL,
			"recovery_codes": setup.RecoveryCodes,
		})
	})))

	a.handle("POST /api/v1/me/2fa/verify", authMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		uid, err := uuid.Parse(r.Context().Value(auth.UserIDKey).(string))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid user id"})
			return
		}
		var req struct {
			Code string `json:"code"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Code == "" {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "code required"})
			return
		}
		if err := authService.VerifyTOTPSetup(r.Context(), uid, req.Code); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"message": "2fa enabled"})
	})))

	a.handle("POST /api/v1/me/2fa/disable", authMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		uid, err := uuid.Parse(r.Context().Value(auth.UserIDKey).(string))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid user id"})
			return
		}
		var req struct {
			Password string `json:"password"`
			Code     string `json:"code"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Password == "" || req.Code == "" {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "password and code required"})
			return
		}
		if err := authService.DisableTOTP(r.Context(), uid, req.Password, req.Code); err != nil {
			status := http.StatusBadRequest
			if err.Error() == "current password is incorrect" {
				status = http.StatusUnauthorized
			}
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"message": "2fa disabled"})
	})))

	a.handle("POST /api/v1/me/2fa/recovery-codes", authMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		uid, err := uuid.Parse(r.Context().Value(auth.UserIDKey).(string))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid user id"})
			return
		}
		var req struct {
			Code string `json:"code"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Code == "" {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "code required"})
			return
		}
		codes, err := authService.RegenerateRecoveryCodes(r.Context(), uid, req.Code)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(map[string][]string{"recovery_codes": codes})
	})))

	a.handleFunc("POST /api/v1/auth/login", authHandler.Login)
	a.handleFunc("POST /api/v1/auth/2fa", authHandler.VerifyTwoFactor)
	a.handleFunc("GET /api/v1/auth/password-reset/status", authHandler.PasswordResetStatus)
	a.handleFunc("POST /api/v1/auth/forgot-password", authHandler.ForgotPassword)
	a.handleFunc("POST /api/v1/auth/reset-password", authHandler.ResetPassword)

	if cfg.IsSelfHosted() {
		slog.Info("mode: self-hosted (registration via setup screen + admin Create user)")
	} else {
		slog.Info("mode: cloud (signup handled by cloud package)")
	}

	a.handle("POST /api/v1/workspaces", authMW(http.HandlerFunc(workspaceHandler.Create)))
	a.handle("GET /api/v1/workspaces", authMW(http.HandlerFunc(workspaceHandler.List)))
	a.handle("PATCH /api/v1/workspaces/{id}", authMW(http.HandlerFunc(workspaceHandler.Rename)))
	a.handle("DELETE /api/v1/workspaces/{id}", authMW(http.HandlerFunc(workspaceHandler.Delete)))
	a.handle("GET /api/v1/workspaces/{id}/projects", authMW(http.HandlerFunc(workspaceHandler.ListProjects)))
	a.handle("GET /api/v1/workspaces/{id}/members", authMW(http.HandlerFunc(workspaceHandler.ListMembers)))
	a.handle("POST /api/v1/workspaces/{id}/members", authMW(http.HandlerFunc(workspaceHandler.AddMember)))
	a.handle("POST /api/v1/workspaces/{id}/users", authMW(http.HandlerFunc(workspaceHandler.CreateUser)))
	a.handle("PATCH /api/v1/workspaces/{id}/members/{userId}", authMW(http.HandlerFunc(workspaceHandler.UpdateMember)))
	a.handle("DELETE /api/v1/workspaces/{id}/members/{userId}", authMW(http.HandlerFunc(workspaceHandler.RemoveMember)))

	a.handle("POST /api/v1/projects", authMW(http.HandlerFunc(projectHandler.Create)))
	a.handle("GET /api/v1/projects", authMW(http.HandlerFunc(projectHandler.List)))
	a.handle("GET /api/v1/projects/{id}", authMW(http.HandlerFunc(projectHandler.Get)))
	a.handle("PUT /api/v1/projects/{id}", authMW(http.HandlerFunc(projectHandler.Update)))
	a.handle("DELETE /api/v1/projects/{id}", authMW(http.HandlerFunc(projectHandler.Delete)))
	a.handle("PUT /api/v1/projects/{id}/smtp", authMW(http.HandlerFunc(projectHandler.UpdateSMTP)))
	a.handle("PUT /api/v1/projects/{id}/unsubscribe-template", authMW(http.HandlerFunc(projectHandler.UpdateUnsubscribeTemplate)))
	a.handle("GET /api/v1/projects/{id}/bounce-webhook", authMW(http.HandlerFunc(projectHandler.GetBounceWebhook)))
	a.handle("POST /api/v1/projects/{id}/bounce-webhook/rotate", authMW(http.HandlerFunc(projectHandler.RotateBounceToken)))
	a.handle("GET /api/v1/projects/{id}/bounce-imap", authMW(http.HandlerFunc(projectHandler.GetBounceIMAP)))
	a.handle("PUT /api/v1/projects/{id}/bounce-imap", authMW(http.HandlerFunc(projectHandler.UpdateBounceIMAP)))

	bounceWebhookHandler := handler.NewBounceWebhookHandler(queries, a.suppressions)
	a.handleFunc("POST /webhooks/bounces/{projectId}", bounceWebhookHandler.Receive)

	complaintWebhookHandler := handler.NewComplaintWebhookHandler(queries, a.suppressions)
	a.handleFunc("POST /webhooks/complaints/{projectId}", complaintWebhookHandler.Receive)

	a.handle("POST /api/v1/projects/{id}/subscribers", eitherAuth(http.HandlerFunc(subscriberHandler.Create)))
	a.handle("GET /api/v1/projects/{id}/subscribers", eitherAuth(http.HandlerFunc(subscriberHandler.List)))
	a.handle("POST /api/v1/projects/{id}/subscribers/bulk", eitherAuth(http.HandlerFunc(subscriberHandler.BulkAction)))
	a.handle("PATCH /api/v1/projects/{id}/subscribers/{subscriberId}", eitherAuth(http.HandlerFunc(subscriberHandler.UpdateStatus)))
	a.handle("DELETE /api/v1/projects/{id}/subscribers/{subscriberId}", eitherAuth(http.HandlerFunc(subscriberHandler.Delete)))
	a.handle("POST /api/v1/projects/{id}/subscribers/import", eitherAuth(http.HandlerFunc(subscriberHandler.Import)))

	if cfg.IsSelfHosted() {
		a.handle("GET /api/v1/instance/settings", authMW(http.HandlerFunc(instanceSettingsHandler.Get)))
		a.handle("PATCH /api/v1/instance/settings", authMW(http.HandlerFunc(instanceSettingsHandler.Update)))
	}

	a.handle("POST /api/v1/projects/{id}/fields", authMW(http.HandlerFunc(fieldHandler.Create)))
	a.handle("GET /api/v1/projects/{id}/fields", eitherAuth(http.HandlerFunc(fieldHandler.List)))
	a.handle("PATCH /api/v1/projects/{id}/fields/{fieldId}", authMW(http.HandlerFunc(fieldHandler.Update)))
	a.handle("DELETE /api/v1/projects/{id}/fields/{fieldId}", authMW(http.HandlerFunc(fieldHandler.Delete)))

	a.handle("GET /api/v1/projects/{id}/tags", eitherAuth(http.HandlerFunc(subscriberHandler.ListTags)))
	a.handle("PUT /api/v1/projects/{id}/subscribers/{subscriberId}/tags", eitherAuth(http.HandlerFunc(subscriberHandler.SetTags)))

	a.handle("POST /api/v1/projects/{id}/newsletters", eitherAuth(http.HandlerFunc(newsletterHandler.Create)))
	a.handle("GET /api/v1/projects/{id}/newsletters", eitherAuth(http.HandlerFunc(newsletterHandler.List)))
	a.handle("PATCH /api/v1/projects/{id}/newsletters/{newsletterId}", eitherAuth(http.HandlerFunc(newsletterHandler.Update)))
	a.handle("DELETE /api/v1/projects/{id}/newsletters/{newsletterId}", eitherAuth(http.HandlerFunc(newsletterHandler.Delete)))
	a.handle("GET /api/v1/projects/{id}/subscribers/{subscriberId}/newsletters", eitherAuth(http.HandlerFunc(newsletterHandler.ListForSubscriber)))
	a.handle("PUT /api/v1/projects/{id}/subscribers/{subscriberId}/newsletters", eitherAuth(http.HandlerFunc(newsletterHandler.SetForSubscriber)))
	a.handle("POST /api/v1/projects/{id}/segments", eitherAuth(http.HandlerFunc(segmentHandler.Create)))
	a.handle("GET /api/v1/projects/{id}/segments", eitherAuth(http.HandlerFunc(segmentHandler.List)))
	a.handle("POST /api/v1/projects/{id}/segments/preview", eitherAuth(http.HandlerFunc(segmentHandler.Preview)))
	a.handle("PATCH /api/v1/projects/{id}/segments/{segmentId}", eitherAuth(http.HandlerFunc(segmentHandler.Update)))
	a.handle("DELETE /api/v1/projects/{id}/segments/{segmentId}", eitherAuth(http.HandlerFunc(segmentHandler.Delete)))

	a.handle("POST /api/v1/projects/{id}/webhooks", eitherAuth(http.HandlerFunc(webhookHandler.Create)))
	a.handle("GET /api/v1/projects/{id}/webhooks", eitherAuth(http.HandlerFunc(webhookHandler.List)))
	a.handle("GET /api/v1/projects/{id}/webhooks/{webhookId}", eitherAuth(http.HandlerFunc(webhookHandler.Get)))
	a.handle("PATCH /api/v1/projects/{id}/webhooks/{webhookId}", eitherAuth(http.HandlerFunc(webhookHandler.Patch)))
	a.handle("DELETE /api/v1/projects/{id}/webhooks/{webhookId}", eitherAuth(http.HandlerFunc(webhookHandler.Delete)))
	a.handle("GET /api/v1/projects/{id}/webhooks/{webhookId}/deliveries", eitherAuth(http.HandlerFunc(webhookHandler.Deliveries)))

	a.handle("GET /api/v1/projects/{id}/suppressions", eitherAuth(http.HandlerFunc(suppressionHandler.List)))
	a.handle("POST /api/v1/projects/{id}/suppressions", eitherAuth(http.HandlerFunc(suppressionHandler.Add)))
	a.handle("DELETE /api/v1/projects/{id}/suppressions/{suppressionId}", eitherAuth(http.HandlerFunc(suppressionHandler.Delete)))

	a.handle("POST /api/v1/projects/{id}/keys", authMW(http.HandlerFunc(apiKeyHandler.Create)))
	a.handle("GET /api/v1/projects/{id}/keys", authMW(http.HandlerFunc(apiKeyHandler.List)))
	a.handle("PATCH /api/v1/projects/{id}/keys/{keyId}", authMW(http.HandlerFunc(apiKeyHandler.UpdateScopes)))
	a.handle("DELETE /api/v1/projects/{id}/keys/{keyId}", authMW(http.HandlerFunc(apiKeyHandler.Delete)))

	a.handle("POST /api/v1/projects/{id}/templates", eitherAuth(http.HandlerFunc(templateHandler.Create)))
	a.handle("GET /api/v1/projects/{id}/templates", eitherAuth(http.HandlerFunc(templateHandler.List)))
	a.handle("GET /api/v1/projects/{id}/templates/library", eitherAuth(http.HandlerFunc(templateHandler.LibraryList)))
	a.handle("POST /api/v1/projects/{id}/templates/library/{libraryId}/use", eitherAuth(http.HandlerFunc(templateHandler.LibraryUse)))
	a.handle("GET /api/v1/projects/{id}/templates/{templateId}", eitherAuth(http.HandlerFunc(templateHandler.Get)))
	a.handle("PUT /api/v1/projects/{id}/templates/{templateId}", eitherAuth(http.HandlerFunc(templateHandler.Update)))
	a.handle("DELETE /api/v1/projects/{id}/templates/{templateId}", eitherAuth(http.HandlerFunc(templateHandler.Delete)))

	a.handle("POST /api/v1/projects/{id}/campaigns", eitherAuth(http.HandlerFunc(campaignHandler.Create)))
	a.handle("GET /api/v1/projects/{id}/campaigns", eitherAuth(http.HandlerFunc(campaignHandler.List)))
	a.handle("DELETE /api/v1/projects/{id}/campaigns/{campaignId}", eitherAuth(http.HandlerFunc(campaignHandler.Delete)))
	a.handle("PATCH /api/v1/projects/{id}/campaigns/{campaignId}", eitherAuth(http.HandlerFunc(campaignHandler.Update)))

	a.handle("POST /api/v1/projects/{id}/smtp/test", authMW(http.HandlerFunc(emailHandler.TestSMTP)))
	a.handle("POST /api/v1/projects/{id}/send", eitherAuth(http.HandlerFunc(emailHandler.Send)))
	a.handle("POST /api/v1/projects/{id}/broadcast", eitherAuth(http.HandlerFunc(emailHandler.Broadcast)))
	a.handle("POST /api/v1/projects/{id}/send/batch", eitherAuth(http.HandlerFunc(emailHandler.BatchSend)))
	a.handle("GET /api/v1/projects/{id}/logs", authMW(http.HandlerFunc(emailHandler.Logs)))
	a.handle("GET /api/v1/projects/{id}/logs/export.csv", authMW(http.HandlerFunc(emailHandler.LogsExport)))
	a.handle("GET /api/v1/projects/{id}/logs/{logId}", authMW(http.HandlerFunc(emailHandler.LogDetail)))
	a.handle("GET /api/v1/projects/{id}/broadcasts", authMW(http.HandlerFunc(emailHandler.ListBroadcasts)))
	a.handle("GET /api/v1/projects/{id}/stats", eitherAuth(http.HandlerFunc(emailHandler.Stats)))

	analyticsHandler := analytics.NewHandler(a.conn)
	a.handle("GET /api/v1/projects/{id}/analytics/overview", authMW(http.HandlerFunc(analyticsHandler.Overview)))
	a.handle("GET /api/v1/projects/{id}/analytics/campaigns", authMW(http.HandlerFunc(analyticsHandler.Campaigns)))
	a.handle("GET /api/v1/projects/{id}/analytics/campaigns/{broadcastId}", authMW(http.HandlerFunc(analyticsHandler.Campaign)))
	a.handle("GET /api/v1/projects/{id}/analytics/audience", authMW(http.HandlerFunc(analyticsHandler.Audience)))
	a.handle("GET /api/v1/projects/{id}/analytics/engagement", authMW(http.HandlerFunc(analyticsHandler.Engagement)))
	a.handle("GET /api/v1/projects/{id}/analytics/export", authMW(http.HandlerFunc(analyticsHandler.Export)))

	a.handleFunc("GET /unsubscribe/{id}/{subscriberId}", emailHandler.UnsubscribePage)
	a.handleFunc("POST /unsubscribe/{id}/{subscriberId}", emailHandler.Unsubscribe)

	a.handleFunc("GET /t/{logId}", trackingHandler.Open)
	a.handleFunc("GET /c/{logId}/{payload}", trackingHandler.Click)
	a.handleFunc("POST /api/v1/projects/{id}/waitlist", waitlistHandler.Join)
	a.handleFunc("OPTIONS /api/v1/projects/{id}/waitlist", waitlistHandler.Join)

	a.handle("GET /api/v1/version", authMW(http.HandlerFunc(releaseHandler.Get)))

	if cfg.IsSelfHosted() {
		a.handle("GET /api/v1/update/auto-status", authMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			userID, _ := r.Context().Value(auth.UserIDKey).(string)
			if !a.IsWorkspaceOwner(r.Context(), userID) {
				w.WriteHeader(http.StatusForbidden)
				json.NewEncoder(w).Encode(map[string]string{"error": "only a workspace owner can view update status"})
				return
			}
			json.NewEncoder(w).Encode(a.watchtower.StatusFresh(r.Context()))
		})))

		a.handle("POST /api/v1/update/trigger", authMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			userID, _ := r.Context().Value(auth.UserIDKey).(string)
			if !a.IsWorkspaceOwner(r.Context(), userID) {
				w.WriteHeader(http.StatusForbidden)
				json.NewEncoder(w).Encode(map[string]string{"error": "only a workspace owner can trigger updates"})
				return
			}
			if !a.watchtower.Configured() {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]string{"error": "watchtower not configured"})
				return
			}
			status := a.watchtower.StatusFresh(r.Context())
			if !status.Healthy {
				w.WriteHeader(http.StatusBadGateway)
				json.NewEncoder(w).Encode(map[string]string{"error": "watchtower unreachable: " + status.LastError})
				return
			}

			go func() {
				triggerCtx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer cancel()
				if err := a.watchtower.Trigger(triggerCtx); err != nil {
					slog.Error("watchtower trigger failed", "error", err)
				} else {
					slog.Info("watchtower trigger accepted")
				}
			}()

			w.WriteHeader(http.StatusAccepted)
			json.NewEncoder(w).Encode(map[string]string{"message": "update triggered"})
		})))
	}

	a.handleFunc("POST /api/v1/auth/refresh", authHandler.Refresh)
	a.handleFunc("POST /api/v1/auth/logout", authHandler.Logout)
}

func (a *App) serveFrontend() {
	distPath := os.Getenv("FRONTEND_DIST_PATH")
	if distPath == "" {
		distPath = "../frontend/dist"
	}

	if _, err := os.Stat(distPath); os.IsNotExist(err) {
		slog.Warn("frontend dist not found, skipping static file serving")
		return
	}

	frontendFS := os.DirFS(distPath)
	fileServer := http.FileServerFS(frontendFS)

	a.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/unsubscribe/") || strings.HasPrefix(r.URL.Path, "/t/") || strings.HasPrefix(r.URL.Path, "/c/") || strings.HasPrefix(r.URL.Path, "/webhooks/") || r.URL.Path == "/health" {
			http.NotFound(w, r)
			return
		}

		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}

		if _, err := fs.Stat(frontendFS, path); err == nil {
			fileServer.ServeHTTP(w, r)
			return
		}

		indexFile, err := fs.ReadFile(frontendFS, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(indexFile)
	})

	slog.Info("serving frontend", "path", distPath)
}
