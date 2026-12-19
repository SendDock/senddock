package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/senddock/senddock/internal/cache"
	"github.com/senddock/senddock/internal/db"
	"github.com/senddock/senddock/internal/handler"
	"github.com/senddock/senddock/internal/metrics"
	"github.com/senddock/senddock/internal/middleware"
	"github.com/senddock/senddock/internal/netguard"
	"github.com/senddock/senddock/internal/service"
	"github.com/senddock/senddock/internal/settings"
	"github.com/senddock/senddock/internal/webhooks"
	"github.com/senddock/senddock/pkg/config"
	"github.com/senddock/senddock/pkg/license"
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
	keyring         *service.Keyring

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

	encKeys, usingFallback := service.ParseEncryptionKeys(cfg.EncryptionKeys, cfg.EncryptionKey, cfg.JWTSecret)
	keyring, err := service.NewKeyring(encKeys)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("configure encryption keys: %w", err)
	}
	if usingFallback {
		slog.Warn("ENCRYPTION_KEY is not set; falling back to JWT_SECRET for stored credentials and license keys. Set ENCRYPTION_KEY or ENCRYPTION_KEYS so signing and encryption secrets can be rotated independently.")
	} else {
		checkCtx, cancelCheck := context.WithTimeout(context.Background(), 5*time.Second)
		checkErr := verifyKeyringAtStartup(checkCtx, conn, keyring)
		cancelCheck()
		if checkErr != nil {
			conn.Close()
			return nil, checkErr
		}
	}

	queries := db.New(conn)
	redisCache := cache.NewRedis(cfg.RedisUrl)

	a := &App{
		cfg:     cfg,
		conn:    conn,
		queries: queries,
		cache:   redisCache,
		mux:     http.NewServeMux(),
		keyring: keyring,
	}

	a.authMiddleware = middleware.Auth([]byte(cfg.JWTSecret))
	a.apiKeyMiddleware = middleware.APIKey(queries)
	a.eitherAuth = middleware.EitherAuth(a.authMiddleware, a.apiKeyMiddleware)
	a.rateLimiter = middleware.NewRateLimiter(redisCache, cfg.RateLimitPerMinute, time.Minute)

	a.settings = settings.NewProvider(queries, keyring)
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
	emailService.SetKeyring(a.keyring, a.conn)
	emailService.SetPreviousSignSecret(cfg.JWTSecretPrevious)
	a.worker = service.NewCampaignWorker(queries, emailService)
	a.broadcastWorker = service.NewBroadcastWorker(queries, emailService)
	a.suppressions = suppressionService
	a.audit = service.NewAuditService(queries)
	a.bouncePoller = service.NewBounceIMAPPoller(queries, a.conn, suppressionService, cfg.JWTSecret)
	a.bouncePoller.SetGuard(a.guard)
	a.bouncePoller.SetKeyring(a.keyring)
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

func verifyKeyringAtStartup(ctx context.Context, conn *sql.DB, kr *service.Keyring) error {
	samples := []struct {
		name  string
		query string
	}{
		{"instance_settings.license_key_encrypted", `SELECT license_key_encrypted FROM instance_settings WHERE license_key_encrypted <> '' LIMIT 1`},
		{"projects.smtp_password_encrypted", `SELECT smtp_password_encrypted FROM projects WHERE smtp_password_encrypted IS NOT NULL AND smtp_password_encrypted <> '' LIMIT 1`},
		{"projects.bounce_imap_password_encrypted", `SELECT bounce_imap_password_encrypted FROM projects WHERE bounce_imap_password_encrypted IS NOT NULL AND bounce_imap_password_encrypted <> '' LIMIT 1`},
	}

	for _, s := range samples {
		var val string
		err := conn.QueryRowContext(ctx, s.query).Scan(&val)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("encryption key check query failed for %s: %w", s.name, err)
		}
		if _, err := kr.Decrypt(val); err != nil {
			return fmt.Errorf("encryption key check failed for %s: configured ENCRYPTION_KEY/ENCRYPTION_KEYS cannot decrypt existing stored data (include the previous key in ENCRYPTION_KEYS for rotation)", s.name)
		}
	}
	return nil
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

func (a *App) SetPasswordResetMailer(m service.PasswordResetMailer) {
	if a.authHandler != nil {
		a.authHandler.SetPasswordReset(m, a.corsOrigin)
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
