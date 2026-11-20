package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/senddock/senddock/internal/analytics"
	"github.com/senddock/senddock/internal/cache"
	"github.com/senddock/senddock/internal/db"
	"github.com/senddock/senddock/internal/handler"
	"github.com/senddock/senddock/internal/metrics"
	"github.com/senddock/senddock/internal/middleware"
	"github.com/senddock/senddock/internal/netguard"
	"github.com/senddock/senddock/internal/service"
	"github.com/senddock/senddock/internal/settings"
	"github.com/senddock/senddock/internal/webhooks"
	"github.com/senddock/senddock/pkg/auth"
	"github.com/senddock/senddock/pkg/config"
	"github.com/senddock/senddock/pkg/license"

	"github.com/google/uuid"
	_ "github.com/lib/pq"
)

type App struct {
	cfg config.Config

	conn    *sql.DB
	queries *db.Queries
	cache   *cache.Redis

	mux    *http.ServeMux
	routes []string

	authMiddleware   func(http.Handler) http.Handler
	apiKeyMiddleware func(http.Handler) http.Handler
	eitherAuth       func(http.Handler) http.Handler
	rateLimiter      *middleware.RateLimiter

	worker          *service.CampaignWorker
	broadcastWorker *service.BroadcastWorker
	webhooks        *webhooks.Service
	suppressions    *service.SuppressionService
	audit           *service.AuditService
	bouncePoller    *service.BounceIMAPPoller
	workspaces      *service.WorkspaceService
	projects        *service.ProjectService
	subscribers     *service.SubscriberService
	watchtower      *service.WatchtowerClient
	authHandler     *handler.AuthHandler
	settings        *settings.Provider
	guard           *netguard.Policy

	server *http.Server

	dbHealthLastSuccess atomic.Int64
}

func New(cfg config.Config) (*App, error) {
	if len(cfg.JWTSecret) < 32 {
		return nil, errors.New("JWT_SECRET must be at least 32 characters")
	}
	if cfg.DatabaseUrl == "" {
		return nil, errors.New("DATABASE_URL is required")
	}

	conn, err := sql.Open("postgres", cfg.DatabaseUrl)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	conn.SetMaxOpenConns(25)
	conn.SetMaxIdleConns(5)
	conn.SetConnMaxLifetime(5 * time.Minute)
	conn.SetConnMaxIdleTime(2 * time.Minute)
	if err := conn.Ping(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	slog.Info("connected to postgresql")

	queries := db.New(conn)
	redisCache := cache.NewRedis(cfg.RedisUrl)

	a := &App{
		cfg:     cfg,
		conn:    conn,
		queries: queries,
		cache:   redisCache,
		mux:     http.NewServeMux(),
	}

	a.authMiddleware = middleware.Auth([]byte(cfg.JWTSecret))
	a.apiKeyMiddleware = middleware.APIKey(queries)
	a.eitherAuth = middleware.EitherAuth(a.authMiddleware, a.apiKeyMiddleware)
	a.rateLimiter = middleware.NewRateLimiter(redisCache, cfg.RateLimitPerMinute, time.Minute)

	a.settings = settings.NewProvider(queries, secretCipher{secret: cfg.JWTSecret})
	settingsCtx, cancelSettings := context.WithTimeout(context.Background(), 10*time.Second)
	err = a.settings.Load(settingsCtx, settings.LoadOptions{
		EnvPublicURL:  cfg.PublicURL,
		EnvLicenseKey: os.Getenv("SENDDOCK_LICENSE_KEY"),
		EnvWins:       !cfg.IsSelfHosted(),
	})
	cancelSettings()
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("load instance settings: %w", err)
	}

	handler.SetSecureCookieResolver(func() bool {
		return strings.HasPrefix(a.settings.PublicURL(), "https://") || strings.HasPrefix(cfg.FrontendURL, "https://")
	})

	a.guard = netguard.NewPolicy(
		func() bool { return !cfg.IsCloud && a.settings.AllowPrivateDestinations() },
		netguard.ParseAllowedPorts(cfg.WebhookAllowedPorts),
	)

	a.webhooks = webhooks.NewService(queries)
	a.webhooks.SetGuard(a.guard)
	suppressionService := service.NewSuppressionService(queries)
	emailService := service.NewEmailService(queries, a.settings, cfg.JWTSecret, redisCache, a.webhooks, suppressionService)
	emailService.SetGuard(a.guard)
	a.worker = service.NewCampaignWorker(queries, emailService)
	a.broadcastWorker = service.NewBroadcastWorker(queries, emailService)
	a.suppressions = suppressionService
	a.audit = service.NewAuditService(queries)
	a.bouncePoller = service.NewBounceIMAPPoller(queries, a.conn, suppressionService, cfg.JWTSecret)
	a.bouncePoller.SetGuard(a.guard)
	metrics.RegisterQueueDepth(queries)
	a.watchtower = service.NewWatchtowerClient(cfg.WatchtowerURL, cfg.WatchtowerToken)
	if a.watchtower != nil {
		probeCtx, cancelProbe := context.WithTimeout(context.Background(), 5*time.Second)
		if err := a.watchtower.Ping(probeCtx); err != nil {
			slog.Warn("watchtower probe failed, will retry on request", "error", err)
		} else {
			slog.Info("watchtower reachable", "url", cfg.WatchtowerURL)
		}
		cancelProbe()
	}

	recoveryCtx, cancelRecovery := context.WithTimeout(context.Background(), 5*time.Second)
	if err := emailService.RecoverInProgressBroadcasts(recoveryCtx); err != nil {
		slog.Error("broadcast recovery failed", "error", err)
	}
	cancelRecovery()

	a.registerCoreRoutes(emailService)
	a.serveFrontend()

	return a, nil
}

type secretCipher struct {
	secret string
}

func (c secretCipher) Encrypt(plaintext string) (string, error) {
	return service.Encrypt(plaintext, c.secret)
}

func (c secretCipher) Decrypt(ciphertext string) (string, error) {
	return service.Decrypt(ciphertext, c.secret)
}

func (a *App) LicenseKey() string { return a.settings.LicenseKey() }

func (a *App) SetLicenseKey(ctx context.Context, key string) error {
	return a.settings.SetLicenseKey(ctx, key)
}

func (a *App) OnLicenseKeyChange(fn func(key string)) {
	a.settings.OnLicenseKeyChange(fn)
}

func (a *App) IsWorkspaceOwner(ctx context.Context, userID string) bool {
	return handler.IsWorkspaceOwner(ctx, a.queries, userID)
}

const devFrontendOrigin = "http://localhost:5173"

func resolveCORSOrigin(frontendURL, publicURL string) string {
	if frontendURL != "" {
		return frontendURL
	}
	if publicURL != "" {
		return publicURL
	}
	return devFrontendOrigin
}

func (a *App) corsOrigin() string {
	return resolveCORSOrigin(a.cfg.FrontendURL, a.settings.PublicURL())
}

func (a *App) Mux() *http.ServeMux { return a.mux }

func (a *App) RegisteredRoutes() []string {
	out := make([]string, len(a.routes))
	copy(out, a.routes)
	return out
}

func (a *App) handle(pattern string, h http.Handler) {
	a.routes = append(a.routes, pattern)
	a.mux.Handle(pattern, h)
}

func (a *App) handleFunc(pattern string, fn http.HandlerFunc) {
	a.routes = append(a.routes, pattern)
	a.mux.HandleFunc(pattern, fn)
}

func (a *App) DB() *sql.DB { return a.conn }

func (a *App) Webhooks() *webhooks.Service { return a.webhooks }

func (a *App) Audit() *service.AuditService { return a.audit }

func (a *App) Projects() *service.ProjectService { return a.projects }

func (a *App) RegisterUnverified(ctx context.Context, email, password, name string) (string, error) {
	return service.NewAuthService(a.queries, a.conn, a.cfg.JWTSecret).RegisterUnverified(ctx, email, password, name)
}

func (a *App) MarkEmailVerified(ctx context.Context, email string) (string, error) {
	return service.NewAuthService(a.queries, a.conn, a.cfg.JWTSecret).MarkEmailVerified(ctx, email)
}

func (a *App) IsUnverifiedUser(ctx context.Context, email string) (bool, error) {
	return service.NewAuthService(a.queries, a.conn, a.cfg.JWTSecret).IsUnverifiedUser(ctx, email)
}

func (a *App) SetDeviceGate(g handler.DeviceGate) {
	if a.authHandler != nil {
		a.authHandler.SetDeviceGate(g)
	}
}

func (a *App) SetQuotaGate(g service.QuotaGate) {
	if a.subscribers != nil {
		a.subscribers.SetQuotaGate(g)
	}
	if a.projects != nil {
		a.projects.SetQuotaGate(g)
	}
	if a.workspaces != nil {
		a.workspaces.SetQuotaGate(g)
	}
}

func (a *App) RateLimitAllow(ctx context.Context, key string, limit int64, window time.Duration) bool {
	if a.cache == nil {
		return true
	}
	count, err := a.cache.Increment(ctx, "ratelimit:cloud:"+key, window)
	if err != nil {
		return true
	}
	return count <= limit
}

func (a *App) IssueSession(ctx context.Context, w http.ResponseWriter, userID string) error {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return err
	}
	tokens, err := service.NewAuthService(a.queries, a.conn, a.cfg.JWTSecret).IssueTokens(ctx, uid)
	if err != nil {
		return err
	}
	handler.SetAuthCookies(w, tokens)
	return nil
}

func (a *App) SetLicenseGate(gate license.Gate) {
	if a.workspaces != nil {
		a.workspaces.SetLicenseGate(gate)
	}
}

func (a *App) WithAuth(h http.Handler) http.Handler {
	return a.authMiddleware(h)
}

func (a *App) WithAPIAuth(h http.Handler) http.Handler {
	return a.eitherAuth(h)
}

func (a *App) Run(ctx context.Context) error {
	a.startDBHealthMonitor(ctx)
	a.worker.Start()
	a.broadcastWorker.Start(ctx)
	a.webhooks.Start(ctx)
	a.bouncePoller.Start(ctx)

	wrapped := middleware.Security(
		middleware.LimitBody(
			a.rateLimiter.Middleware(
				middleware.CORS(a.corsOrigin)(a.mux),
			),
		),
	)

	rootMux := http.NewServeMux()
	rootMux.HandleFunc("GET /health", a.healthHandler)
	rootMux.HandleFunc("GET /.well-known/security.txt", serveSecurityTxt)
	rootMux.HandleFunc("GET /security.txt", serveSecurityTxt)
	rootMux.Handle("GET /metrics", metrics.Handler())
	rootMux.Handle("/", wrapped)

	a.server = &http.Server{
		Addr:         "0.0.0.0:" + a.cfg.Port,
		Handler:      rootMux,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
		ErrorLog:     slog.NewLogLogger(slog.Default().Handler(), slog.LevelError),
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("server running", "port", a.cfg.Port)
		err := a.server.ListenAndServe()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
		slog.Info("shutdown signal received, draining")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return a.server.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}

func (a *App) healthHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	last := a.dbHealthLastSuccess.Load()
	ageSec := time.Now().Unix() - last
	if last == 0 || ageSec > 60 {
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]any{"status": "db_unreachable", "last_db_check_age_s": ageSec})
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"status": "ok", "last_db_check_age_s": ageSec})
}

const securityTxtBody = "Contact: https://github.com/SendDock/senddock/security/advisories/new\n" +
	"Contact: mailto:security@senddock.dev\n" +
	"Policy: https://github.com/SendDock/senddock/blob/main/SECURITY.md\n" +
	"Preferred-Languages: en, es\n" +
	"Expires: 2027-12-31T23:59:59.000Z\n"

func serveSecurityTxt(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(securityTxtBody))
}

func (a *App) startDBHealthMonitor(ctx context.Context) {
	pingCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := a.conn.PingContext(pingCtx); err == nil {
		a.dbHealthLastSuccess.Store(time.Now().Unix())
	} else {
		slog.Error("startup db ping failed", "error", err)
	}
	cancel()

	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				pctx, pcancel := context.WithTimeout(context.Background(), 5*time.Second)
				err := a.conn.PingContext(pctx)
				pcancel()
				if err != nil {
					slog.Error("background db ping failed", "error", err)
					continue
				}
				a.dbHealthLastSuccess.Store(time.Now().Unix())
			}
		}
	}()
}

func (a *App) Close() error {
	if a.cache != nil {
		a.cache.Close()
	}
	if a.conn != nil {
		return a.conn.Close()
	}
	return nil
}

func (a *App) registerCoreRoutes(emailService *service.EmailService) {
	cfg := a.cfg
	queries := a.queries

	authService := service.NewAuthService(queries, a.conn, cfg.JWTSecret)
	authHandler := handler.NewAuthHandler(authService)
	if a.cache != nil {
		authHandler.SetLoginLimiter(a.cache)
	}
	a.authHandler = authHandler

	projectService := service.NewProjectService(queries, cfg.JWTSecret)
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

	releaseService := service.NewReleaseService(a.cache, cfg.DeploymentModeName())
	releaseHandler := handler.NewReleaseHandler(releaseService)

	waitlistHandler := handler.NewWaitlistHandler(subscriberService, emailService)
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

	a.handle("POST /api/v1/projects/{id}/subscribers", authMW(http.HandlerFunc(subscriberHandler.Create)))
	a.handle("GET /api/v1/projects/{id}/subscribers", authMW(http.HandlerFunc(subscriberHandler.List)))
	a.handle("POST /api/v1/projects/{id}/subscribers/bulk", authMW(http.HandlerFunc(subscriberHandler.BulkAction)))
	a.handle("PATCH /api/v1/projects/{id}/subscribers/{subscriberId}", authMW(http.HandlerFunc(subscriberHandler.UpdateStatus)))
	a.handle("DELETE /api/v1/projects/{id}/subscribers/{subscriberId}", authMW(http.HandlerFunc(subscriberHandler.Delete)))
	a.handle("POST /api/v1/projects/{id}/subscribers/import", eitherAuth(http.HandlerFunc(subscriberHandler.Import)))

	if cfg.IsSelfHosted() {
		a.handle("GET /api/v1/instance/settings", authMW(http.HandlerFunc(instanceSettingsHandler.Get)))
		a.handle("PATCH /api/v1/instance/settings", authMW(http.HandlerFunc(instanceSettingsHandler.Update)))
	}

	a.handle("POST /api/v1/projects/{id}/fields", authMW(http.HandlerFunc(fieldHandler.Create)))
	a.handle("GET /api/v1/projects/{id}/fields", authMW(http.HandlerFunc(fieldHandler.List)))
	a.handle("PATCH /api/v1/projects/{id}/fields/{fieldId}", authMW(http.HandlerFunc(fieldHandler.Update)))
	a.handle("DELETE /api/v1/projects/{id}/fields/{fieldId}", authMW(http.HandlerFunc(fieldHandler.Delete)))

	a.handle("GET /api/v1/projects/{id}/tags", authMW(http.HandlerFunc(subscriberHandler.ListTags)))
	a.handle("PUT /api/v1/projects/{id}/subscribers/{subscriberId}/tags", authMW(http.HandlerFunc(subscriberHandler.SetTags)))

	a.handle("POST /api/v1/projects/{id}/newsletters", authMW(http.HandlerFunc(newsletterHandler.Create)))
	a.handle("GET /api/v1/projects/{id}/newsletters", authMW(http.HandlerFunc(newsletterHandler.List)))
	a.handle("PATCH /api/v1/projects/{id}/newsletters/{newsletterId}", authMW(http.HandlerFunc(newsletterHandler.Update)))
	a.handle("DELETE /api/v1/projects/{id}/newsletters/{newsletterId}", authMW(http.HandlerFunc(newsletterHandler.Delete)))
	a.handle("GET /api/v1/projects/{id}/subscribers/{subscriberId}/newsletters", authMW(http.HandlerFunc(newsletterHandler.ListForSubscriber)))
	a.handle("PUT /api/v1/projects/{id}/subscribers/{subscriberId}/newsletters", authMW(http.HandlerFunc(newsletterHandler.SetForSubscriber)))
	a.handle("POST /api/v1/projects/{id}/segments", authMW(http.HandlerFunc(segmentHandler.Create)))
	a.handle("GET /api/v1/projects/{id}/segments", authMW(http.HandlerFunc(segmentHandler.List)))
	a.handle("POST /api/v1/projects/{id}/segments/preview", authMW(http.HandlerFunc(segmentHandler.Preview)))
	a.handle("PATCH /api/v1/projects/{id}/segments/{segmentId}", authMW(http.HandlerFunc(segmentHandler.Update)))
	a.handle("DELETE /api/v1/projects/{id}/segments/{segmentId}", authMW(http.HandlerFunc(segmentHandler.Delete)))

	a.handle("POST /api/v1/projects/{id}/webhooks", authMW(http.HandlerFunc(webhookHandler.Create)))
	a.handle("GET /api/v1/projects/{id}/webhooks", authMW(http.HandlerFunc(webhookHandler.List)))
	a.handle("GET /api/v1/projects/{id}/webhooks/{webhookId}", authMW(http.HandlerFunc(webhookHandler.Get)))
	a.handle("PATCH /api/v1/projects/{id}/webhooks/{webhookId}", authMW(http.HandlerFunc(webhookHandler.Patch)))
	a.handle("DELETE /api/v1/projects/{id}/webhooks/{webhookId}", authMW(http.HandlerFunc(webhookHandler.Delete)))
	a.handle("GET /api/v1/projects/{id}/webhooks/{webhookId}/deliveries", authMW(http.HandlerFunc(webhookHandler.Deliveries)))

	a.handle("GET /api/v1/projects/{id}/suppressions", authMW(http.HandlerFunc(suppressionHandler.List)))
	a.handle("POST /api/v1/projects/{id}/suppressions", authMW(http.HandlerFunc(suppressionHandler.Add)))
	a.handle("DELETE /api/v1/projects/{id}/suppressions/{suppressionId}", authMW(http.HandlerFunc(suppressionHandler.Delete)))

	a.handle("POST /api/v1/projects/{id}/keys", authMW(http.HandlerFunc(apiKeyHandler.Create)))
	a.handle("GET /api/v1/projects/{id}/keys", authMW(http.HandlerFunc(apiKeyHandler.List)))
	a.handle("DELETE /api/v1/projects/{id}/keys/{keyId}", authMW(http.HandlerFunc(apiKeyHandler.Delete)))

	a.handle("POST /api/v1/projects/{id}/templates", authMW(http.HandlerFunc(templateHandler.Create)))
	a.handle("GET /api/v1/projects/{id}/templates", authMW(http.HandlerFunc(templateHandler.List)))
	a.handle("GET /api/v1/projects/{id}/templates/library", authMW(http.HandlerFunc(templateHandler.LibraryList)))
	a.handle("POST /api/v1/projects/{id}/templates/library/{libraryId}/use", authMW(http.HandlerFunc(templateHandler.LibraryUse)))
	a.handle("GET /api/v1/projects/{id}/templates/{templateId}", authMW(http.HandlerFunc(templateHandler.Get)))
	a.handle("PUT /api/v1/projects/{id}/templates/{templateId}", authMW(http.HandlerFunc(templateHandler.Update)))
	a.handle("DELETE /api/v1/projects/{id}/templates/{templateId}", authMW(http.HandlerFunc(templateHandler.Delete)))

	a.handle("POST /api/v1/projects/{id}/campaigns", authMW(http.HandlerFunc(campaignHandler.Create)))
	a.handle("GET /api/v1/projects/{id}/campaigns", authMW(http.HandlerFunc(campaignHandler.List)))
	a.handle("DELETE /api/v1/projects/{id}/campaigns/{campaignId}", authMW(http.HandlerFunc(campaignHandler.Delete)))
	a.handle("PATCH /api/v1/projects/{id}/campaigns/{campaignId}", authMW(http.HandlerFunc(campaignHandler.Update)))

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

	a.handle("GET /api/v1/update/auto-status", authMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(a.watchtower.StatusFresh(r.Context()))
	})))

	a.handle("POST /api/v1/update/trigger", authMW(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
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
