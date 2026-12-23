package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/senddock/senddock/internal/service"
	"golang.org/x/crypto/bcrypt"
)

type stubQuotaGate struct {
	countFn      func(ctx context.Context, projectID string) int
	maxSubs      int
	blockProject bool
	blockWS      bool
}

func (g *stubQuotaGate) AllowSubscribers(ctx context.Context, projectID string, adding int) error {
	if g.maxSubs >= 0 && g.countFn(ctx, projectID)+adding > g.maxSubs {
		return errors.New("subscriber limit reached")
	}
	return nil
}

func (g *stubQuotaGate) AllowProject(_ context.Context, _ string) error {
	if g.blockProject {
		return errors.New("project limit reached")
	}
	return nil
}

func (g *stubQuotaGate) AllowMember(_ context.Context, _ string) error {
	return nil
}

func (g *stubQuotaGate) AllowWorkspace(_ context.Context, _ string) error {
	if g.blockWS {
		return errors.New("workspace limit reached")
	}
	return nil
}

func TestSecurity_TwoFactorTokenCannotBypassAuth(t *testing.T) {
	f := newIsolationFixture(t)
	ctx := context.Background()

	hash, err := bcrypt.GenerateFromPassword([]byte("StrongPassword123!"), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	if _, err := f.app.conn.ExecContext(ctx, `UPDATE users SET password_hash = $1 WHERE id = $2`, string(hash), f.wsA.owner.id); err != nil {
		t.Fatalf("set password hash: %v", err)
	}

	authSvc := service.NewAuthService(f.app.queries, f.app.conn, f.app.cfg.JWTSecret)
	if _, err := authSvc.SetupTOTP(ctx, f.wsA.owner.id); err != nil {
		t.Fatalf("SetupTOTP: %v", err)
	}
	if err := f.app.queries.EnableUserTotp(ctx, f.wsA.owner.id); err != nil {
		t.Fatalf("EnableUserTotp: %v", err)
	}

	payload, _ := json.Marshal(map[string]any{
		"email":    f.wsA.owner.email,
		"password": "StrongPassword123!",
	})
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(payload))
	loginReq.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	f.app.Mux().ServeHTTP(rr, loginReq)
	if rr.Code != http.StatusOK {
		t.Fatalf("login with 2FA expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var body struct {
		Requires2FA    bool   `json:"requires_2fa"`
		TwoFactorToken string `json:"two_factor_token"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode login: %v", err)
	}
	if !body.Requires2FA || body.TwoFactorToken == "" {
		t.Fatalf("expected 2FA challenge, got %+v", body)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.AddCookie(&http.Cookie{Name: "access_token", Value: body.TwoFactorToken})
	rec := httptest.NewRecorder()
	f.app.Mux().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("2FA pending token MUST NOT authenticate /api/v1/me: got %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestSecurity_ViewerCannotSelfPromoteToInstanceOwner(t *testing.T) {
	f := newIsolationFixture(t)

	rr := f.doAsUser(f.wsA.viewer, http.MethodPost, "/api/v1/workspaces", map[string]any{
		"name": "Viewer Escalation WS",
	})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("viewer creating workspace expected 403, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.viewer, http.MethodPatch, "/api/v1/instance/settings", map[string]any{
		"allow_private_destinations": true,
	})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("viewer updating instance settings expected 403, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPost, "/api/v1/workspaces", map[string]any{
		"name": "Owner Second WS",
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("owner creating second workspace expected 201, got %d (%s)", rr.Code, rr.Body.String())
	}
}

func TestSecurity_RBACClosedOnProjectCreateBounceSMTPTestAndUpdate(t *testing.T) {
	f := newIsolationFixture(t)
	pid := f.wsA.p1.id.String()

	cases := []struct {
		name   string
		actor  isoUser
		method string
		path   string
		body   any
	}{
		{"viewer create project", f.wsA.viewer, http.MethodPost, "/api/v1/projects", map[string]any{"workspace_id": f.wsA.id.String(), "name": "Rogue"}},
		{"developer create project", f.wsA.developer, http.MethodPost, "/api/v1/projects", map[string]any{"workspace_id": f.wsA.id.String(), "name": "Rogue"}},
		{"viewer get bounce token", f.wsA.viewer, http.MethodGet, "/api/v1/projects/" + pid + "/bounce-webhook", nil},
		{"developer get bounce token", f.wsA.developer, http.MethodGet, "/api/v1/projects/" + pid + "/bounce-webhook", nil},
		{"viewer smtp test", f.wsA.viewer, http.MethodPost, "/api/v1/projects/" + pid + "/smtp/test", nil},
		{"developer smtp test", f.wsA.developer, http.MethodPost, "/api/v1/projects/" + pid + "/smtp/test", nil},
		{"viewer update status", f.wsA.viewer, http.MethodGet, "/api/v1/update/auto-status", nil},
		{"viewer trigger update", f.wsA.viewer, http.MethodPost, "/api/v1/update/trigger", nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rr := f.doAsUser(tc.actor, tc.method, tc.path, tc.body)
			if rr.Code != http.StatusForbidden {
				t.Fatalf("%s: expected 403, got %d (%s)", tc.name, rr.Code, rr.Body.String())
			}
		})
	}
}

func TestSecurity_SubscriberQuotaEnforcedOnCreateAndBulkImport(t *testing.T) {
	f := newIsolationFixture(t)
	pid := f.wsA.p1.id.String()
	var baseline int
	if err := f.app.conn.QueryRow(`SELECT COUNT(*) FROM subscribers WHERE project_id = $1`, pid).Scan(&baseline); err != nil {
		t.Fatalf("baseline count: %v", err)
	}
	gate := &stubQuotaGate{
		maxSubs: baseline + 2,
		countFn: func(ctx context.Context, projectID string) int {
			var n int
			_ = f.app.conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM subscribers WHERE project_id = $1`, projectID).Scan(&n)
			return n
		},
	}
	f.app.SetQuotaGate(gate)

	rr := f.doAsUser(f.wsA.owner, http.MethodPost, fmt.Sprintf("/api/v1/projects/%s/subscribers/import?validate_mx=false&validate_disposable=false", pid), []map[string]any{
		{"email": "q1@example.com"},
		{"email": "q2@example.com"},
		{"email": "q3@example.com"},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("partial import expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var res struct {
		Imported int `json:"imported"`
		Rejected []struct {
			Reason string `json:"reason"`
		} `json:"rejected"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode import: %v", err)
	}
	if res.Imported != 2 || len(res.Rejected) != 1 || res.Rejected[0].Reason != "quota_exceeded" {
		t.Fatalf("unexpected import quota result: %+v", res)
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPost, fmt.Sprintf("/api/v1/projects/%s/subscribers/import?validate_mx=false&validate_disposable=false", pid), []map[string]any{
		{"email": "q4@example.com"},
	})
	if rr.Code != http.StatusPaymentRequired {
		t.Fatalf("import when already at cap expected 402, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPost, fmt.Sprintf("/api/v1/projects/%s/subscribers", pid), map[string]any{
		"email": "q5@example.com",
	})
	if rr.Code != http.StatusPaymentRequired || !strings.Contains(rr.Body.String(), "limit") {
		t.Fatalf("single create when at cap expected 402 with limit error, got %d (%s)", rr.Code, rr.Body.String())
	}
}
