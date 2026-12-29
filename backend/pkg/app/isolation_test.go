package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/senddock/senddock/internal/db"
	"github.com/senddock/senddock/internal/service"
	"github.com/senddock/senddock/pkg/config"
)

type isoUser struct {
	id    uuid.UUID
	email string
	token string
}

type isoProject struct {
	id            uuid.UUID
	name          string
	apiKey        string
	apiKeyID      uuid.UUID
	bounceToken   string
	subscriberID  uuid.UUID
	subscriberRef string
	fieldID       uuid.UUID
	newsletterID  uuid.UUID
	segmentID     uuid.UUID
	webhookID     uuid.UUID
	suppressionID uuid.UUID
	templateID    uuid.UUID
	campaignID    uuid.UUID
	logID         uuid.UUID
	broadcastID   uuid.UUID
}

type isoWorkspace struct {
	id        uuid.UUID
	name      string
	owner     isoUser
	admin     isoUser
	developer isoUser
	viewer    isoUser
	p1        isoProject
	p2        isoProject
}

type allowAllLicenseGate struct{}

func (allowAllLicenseGate) AllowsFeature(_ context.Context, _ string) bool { return true }

type isoFixture struct {
	t      *testing.T
	app    *App
	secret string
	wsA    isoWorkspace
	wsB    isoWorkspace
}

func newIsolationFixture(t *testing.T) *isoFixture {
	t.Helper()

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping cross-project isolation suite")
	}

	secret := "isolation-test-jwt-secret-must-be-32-chars-minimum"
	cfg := config.Config{
		Port:               "0",
		DatabaseUrl:        dsn,
		JWTSecret:          secret,
		PublicURL:          "https://mail.isolation.test",
		RateLimitPerMinute: 6000,
	}

	a, err := New(cfg)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	a.workspaces.SetLicenseGate(allowAllLicenseGate{})
	t.Cleanup(func() { _ = a.Close() })

	prevSettings := a.settings.Current()
	nextSettings := prevSettings
	nextSettings.PublicURL = cfg.PublicURL
	if _, err := a.settings.Update(context.Background(), nextSettings); err != nil {
		t.Fatalf("set test public_url: %v", err)
	}
	t.Cleanup(func() {
		_, _ = a.settings.Update(context.Background(), prevSettings)
	})

	f := &isoFixture{
		t:      t,
		app:    a,
		secret: secret,
	}

	tag := uuid.NewString()[:8]
	f.wsA = f.seedWorkspace("iso-a-" + tag)
	f.wsB = f.seedWorkspace("iso-b-" + tag)

	t.Cleanup(func() {
		ctx := context.Background()
		for _, ws := range []isoWorkspace{f.wsA, f.wsB} {
			_, _ = a.conn.ExecContext(ctx, `DELETE FROM workspaces WHERE id = $1`, ws.id)
			for _, u := range []isoUser{ws.owner, ws.admin, ws.developer, ws.viewer} {
				_, _ = a.conn.ExecContext(ctx, `DELETE FROM users WHERE id = $1`, u.id)
			}
		}
	})

	return f
}

func (f *isoFixture) seedUser(prefix string) isoUser {
	f.t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("%s-%s@isolation.test", prefix, uuid.NewString()[:8])
	u, err := f.app.queries.CreateUser(ctx, db.CreateUserParams{
		Email:        email,
		PasswordHash: sql.NullString{String: "$2a$10$abcdefghijklmnopqrstuv12345678901234567890123456789012", Valid: true},
		Name:         prefix,
	})
	if err != nil {
		f.t.Fatalf("CreateUser(%s): %v", prefix, err)
	}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"sub": u.ID.String(),
		"exp": time.Now().Add(time.Hour).Unix(),
		"iat": time.Now().Unix(),
	}).SignedString([]byte(f.secret))
	if err != nil {
		f.t.Fatalf("sign token(%s): %v", prefix, err)
	}
	return isoUser{id: u.ID, email: u.Email, token: tok}
}

func (f *isoFixture) seedWorkspace(tag string) isoWorkspace {
	f.t.Helper()
	ctx := context.Background()

	owner := f.seedUser(tag + "-owner")
	admin := f.seedUser(tag + "-admin")
	dev := f.seedUser(tag + "-dev")
	viewer := f.seedUser(tag + "-viewer")

	ws, err := f.app.queries.CreateWorkspace(ctx, db.CreateWorkspaceParams{
		Name:      "Workspace " + tag,
		CreatedBy: owner.id,
	})
	if err != nil {
		f.t.Fatalf("CreateWorkspace(%s): %v", tag, err)
	}

	members := []struct {
		uid  uuid.UUID
		role string
	}{
		{owner.id, service.WorkspaceRoleOwner},
		{admin.id, service.WorkspaceRoleAdmin},
		{dev.id, service.WorkspaceRoleDeveloper},
		{viewer.id, service.WorkspaceRoleViewer},
	}
	for _, m := range members {
		if _, err := f.app.queries.AddWorkspaceMember(ctx, db.AddWorkspaceMemberParams{
			WorkspaceID: ws.ID,
			UserID:      m.uid,
			Role:        m.role,
		}); err != nil {
			f.t.Fatalf("AddWorkspaceMember(%s, %s): %v", tag, m.role, err)
		}
	}

	p1 := f.seedProject(ws.ID, owner.id, tag+"-p1")
	p2 := f.seedProject(ws.ID, owner.id, tag+"-p2")

	return isoWorkspace{
		id:        ws.ID,
		name:      ws.Name,
		owner:     owner,
		admin:     admin,
		developer: dev,
		viewer:    viewer,
		p1:        p1,
		p2:        p2,
	}
}

func (f *isoFixture) seedProject(wsID, ownerID uuid.UUID, tag string) isoProject {
	f.t.Helper()
	ctx := context.Background()

	proj, err := f.app.queries.CreateProject(ctx, db.CreateProjectParams{
		UserID:      ownerID,
		Name:        "Project " + tag,
		Description: sql.NullString{String: "desc " + tag, Valid: true},
		WorkspaceID: wsID,
	})
	if err != nil {
		f.t.Fatalf("CreateProject(%s): %v", tag, err)
	}

	bounceToken := proj.BounceToken.String()

	apiKeySvc := service.NewAPIKeyService(f.app.queries)
	keyRes, err := apiKeySvc.Create(ctx, proj.ID.String(), "key-"+tag)
	if err != nil {
		f.t.Fatalf("apiKeySvc.Create(%s): %v", tag, err)
	}

	subEmail := fmt.Sprintf("sub-%s@isolation.test", tag)
	sub, err := f.app.queries.CreateSubscriber(ctx, db.CreateSubscriberParams{
		ProjectID: proj.ID,
		Email:     subEmail,
		Name:      "Sub " + tag,
		Status:    "active",
		Metadata:  json.RawMessage(`{}`),
		Tags:      []string{"qa"},
	})
	if err != nil {
		f.t.Fatalf("CreateSubscriber(%s): %v", tag, err)
	}

	field, err := f.app.queries.CreateFieldDefinition(ctx, db.CreateFieldDefinitionParams{
		ProjectID: proj.ID,
		Key:       "company",
		Label:     "Company",
		FieldType: "text",
	})
	if err != nil {
		f.t.Fatalf("CreateFieldDefinition(%s): %v", tag, err)
	}

	nl, err := f.app.queries.CreateNewsletter(ctx, db.CreateNewsletterParams{
		ProjectID:   proj.ID,
		Name:        "Newsletter " + tag,
		Description: "desc",
	})
	if err != nil {
		f.t.Fatalf("CreateNewsletter(%s): %v", tag, err)
	}

	seg, err := f.app.queries.CreateSegment(ctx, db.CreateSegmentParams{
		ProjectID: proj.ID,
		Name:      "Segment " + tag,
		Predicate: json.RawMessage(`{"op":"and","rules":[]}`),
	})
	if err != nil {
		f.t.Fatalf("CreateSegment(%s): %v", tag, err)
	}

	hook, err := f.app.queries.CreateWebhook(ctx, db.CreateWebhookParams{
		ProjectID: proj.ID,
		Url:       "https://hooks.isolation.test/" + tag,
		Secret:    "whsec_" + tag,
		Events:    []string{"email.sent"},
	})
	if err != nil {
		f.t.Fatalf("CreateWebhook(%s): %v", tag, err)
	}

	sup, err := f.app.queries.UpsertSuppression(ctx, db.UpsertSuppressionParams{
		ProjectID:       proj.ID,
		EmailNormalized: fmt.Sprintf("sup-%s@isolation.test", tag),
		Reason:          "manual",
		Source:          sql.NullString{String: "isolation-test", Valid: true},
	})
	if err != nil {
		f.t.Fatalf("UpsertSuppression(%s): %v", tag, err)
	}

	tpl, err := f.app.queries.CreateTemplate(ctx, db.CreateTemplateParams{
		ProjectID: proj.ID,
		Name:      "Template " + tag,
		Subject:   "Subject " + tag,
		HtmlBody:  "<p>Hello " + tag + "</p>",
		TextBody:  "Hello " + tag,
		Type:      "email",
	})
	if err != nil {
		f.t.Fatalf("CreateTemplate(%s): %v", tag, err)
	}

	camp, err := f.app.queries.CreateCampaign(ctx, db.CreateCampaignParams{
		ProjectID:   proj.ID,
		TemplateID:  tpl.ID,
		Name:        "Campaign " + tag,
		Subject:     "Subject " + tag,
		ScheduledAt: time.Now().Add(24 * time.Hour),
		Variables:   json.RawMessage(`{}`),
	})
	if err != nil {
		f.t.Fatalf("CreateCampaign(%s): %v", tag, err)
	}

	bc, err := f.app.queries.CreateBroadcast(ctx, db.CreateBroadcastParams{
		ProjectID:       proj.ID,
		TemplateID:      tpl.ID,
		Subject:         "Broadcast " + tag,
		Variables:       json.RawMessage(`{}`),
		HtmlFields:      json.RawMessage(`[]`),
		TotalRecipients: 1,
	})
	if err != nil {
		f.t.Fatalf("CreateBroadcast(%s): %v", tag, err)
	}

	logRow, err := f.app.queries.CreateEmailLog(ctx, db.CreateEmailLogParams{
		ProjectID:   proj.ID,
		TemplateID:  uuid.NullUUID{UUID: tpl.ID, Valid: true},
		ToEmail:     subEmail,
		Subject:     "Logged " + tag,
		Status:      "sent",
		BroadcastID: uuid.NullUUID{UUID: bc.ID, Valid: true},
	})
	if err != nil {
		f.t.Fatalf("CreateEmailLog(%s): %v", tag, err)
	}

	return isoProject{
		id:            proj.ID,
		name:          proj.Name,
		apiKey:        keyRes.Key,
		apiKeyID:      keyRes.APIKey.ID,
		bounceToken:   bounceToken,
		subscriberID:  sub.ID,
		subscriberRef: subEmail,
		fieldID:       field.ID,
		newsletterID:  nl.ID,
		segmentID:     seg.ID,
		webhookID:     hook.ID,
		suppressionID: sup.ID,
		templateID:    tpl.ID,
		campaignID:    camp.ID,
		logID:         logRow.ID,
		broadcastID:   bc.ID,
	}
}

func (f *isoFixture) doAsUser(u isoUser, method, path string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			f.t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if u.token != "" {
		req.AddCookie(&http.Cookie{Name: "access_token", Value: u.token})
	}
	rr := httptest.NewRecorder()
	f.app.Mux().ServeHTTP(rr, req)
	return rr
}

func (f *isoFixture) doAsAPIKey(rawKey, method, path string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			f.t.Fatalf("marshal body: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+rawKey)
	rr := httptest.NewRecorder()
	f.app.Mux().ServeHTTP(rr, req)
	return rr
}

type routeCase struct {
	pattern string
	method  string
	path    func(target isoWorkspace, proj isoProject) string
	body    func(target isoWorkspace, proj isoProject) any
}

func crossTenantRouteCases() []routeCase {
	return []routeCase{
		{
			pattern: "PATCH /api/v1/workspaces/{id}",
			method:  http.MethodPatch,
			path:    func(w isoWorkspace, _ isoProject) string { return "/api/v1/workspaces/" + w.id.String() },
			body:    func(_ isoWorkspace, _ isoProject) any { return map[string]any{"name": "pwned"} },
		},
		{
			pattern: "DELETE /api/v1/workspaces/{id}",
			method:  http.MethodDelete,
			path:    func(w isoWorkspace, _ isoProject) string { return "/api/v1/workspaces/" + w.id.String() },
		},
		{
			pattern: "GET /api/v1/workspaces/{id}/projects",
			method:  http.MethodGet,
			path:    func(w isoWorkspace, _ isoProject) string { return "/api/v1/workspaces/" + w.id.String() + "/projects" },
		},
		{
			pattern: "GET /api/v1/workspaces/{id}/members",
			method:  http.MethodGet,
			path:    func(w isoWorkspace, _ isoProject) string { return "/api/v1/workspaces/" + w.id.String() + "/members" },
		},
		{
			pattern: "POST /api/v1/workspaces/{id}/members",
			method:  http.MethodPost,
			path:    func(w isoWorkspace, _ isoProject) string { return "/api/v1/workspaces/" + w.id.String() + "/members" },
			body:    func(w isoWorkspace, _ isoProject) any { return map[string]any{"email": w.viewer.email, "role": "admin"} },
		},
		{
			pattern: "POST /api/v1/workspaces/{id}/users",
			method:  http.MethodPost,
			path:    func(w isoWorkspace, _ isoProject) string { return "/api/v1/workspaces/" + w.id.String() + "/users" },
			body: func(_ isoWorkspace, _ isoProject) any {
				return map[string]any{"email": "intruder@isolation.test", "name": "Intruder", "password": "Password123!", "role": "viewer"}
			},
		},
		{
			pattern: "PATCH /api/v1/workspaces/{id}/members/{userId}",
			method:  http.MethodPatch,
			path: func(w isoWorkspace, _ isoProject) string {
				return "/api/v1/workspaces/" + w.id.String() + "/members/" + w.viewer.id.String()
			},
			body: func(_ isoWorkspace, _ isoProject) any { return map[string]any{"role": "admin"} },
		},
		{
			pattern: "DELETE /api/v1/workspaces/{id}/members/{userId}",
			method:  http.MethodDelete,
			path: func(w isoWorkspace, _ isoProject) string {
				return "/api/v1/workspaces/" + w.id.String() + "/members/" + w.viewer.id.String()
			},
		},
		{
			pattern: "GET /api/v1/projects/{id}",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() },
		},
		{
			pattern: "PUT /api/v1/projects/{id}",
			method:  http.MethodPut,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() },
			body:    func(_ isoWorkspace, _ isoProject) any { return map[string]any{"name": "pwned"} },
		},
		{
			pattern: "DELETE /api/v1/projects/{id}",
			method:  http.MethodDelete,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() },
		},
		{
			pattern: "PUT /api/v1/projects/{id}/smtp",
			method:  http.MethodPut,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/smtp" },
			body: func(_ isoWorkspace, _ isoProject) any {
				return map[string]any{"smtp_host": "smtp.example.com", "smtp_port": 587, "smtp_user": "u", "smtp_password": "p"}
			},
		},
		{
			pattern: "PUT /api/v1/projects/{id}/unsubscribe-template",
			method:  http.MethodPut,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/unsubscribe-template" },
			body:    func(_ isoWorkspace, p isoProject) any { return map[string]any{"template_id": p.templateID.String()} },
		},
		{
			pattern: "GET /api/v1/projects/{id}/bounce-webhook",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/bounce-webhook" },
		},
		{
			pattern: "POST /api/v1/projects/{id}/bounce-webhook/rotate",
			method:  http.MethodPost,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/bounce-webhook/rotate" },
		},
		{
			pattern: "GET /api/v1/projects/{id}/bounce-imap",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/bounce-imap" },
		},
		{
			pattern: "PUT /api/v1/projects/{id}/bounce-imap",
			method:  http.MethodPut,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/bounce-imap" },
			body:    func(_ isoWorkspace, _ isoProject) any { return map[string]any{"host": "imap.example.com", "port": 993, "user": "u", "enabled": false} },
		},
		{
			pattern: "POST /api/v1/projects/{id}/subscribers",
			method:  http.MethodPost,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/subscribers" },
			body:    func(_ isoWorkspace, _ isoProject) any { return map[string]any{"email": "x@isolation.test"} },
		},
		{
			pattern: "GET /api/v1/projects/{id}/subscribers",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/subscribers" },
		},
		{
			pattern: "POST /api/v1/projects/{id}/subscribers/bulk",
			method:  http.MethodPost,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/subscribers/bulk" },
			body: func(_ isoWorkspace, p isoProject) any {
				return map[string]any{"action": "unsubscribe", "ids": []string{p.subscriberID.String()}}
			},
		},
		{
			pattern: "PATCH /api/v1/projects/{id}/subscribers/{subscriberId}",
			method:  http.MethodPatch,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/subscribers/" + p.subscriberID.String()
			},
			body: func(_ isoWorkspace, _ isoProject) any { return map[string]any{"status": "unsubscribed"} },
		},
		{
			pattern: "DELETE /api/v1/projects/{id}/subscribers/{subscriberId}",
			method:  http.MethodDelete,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/subscribers/" + p.subscriberID.String()
			},
		},
		{
			pattern: "POST /api/v1/projects/{id}/subscribers/import",
			method:  http.MethodPost,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/subscribers/import" },
			body:    func(_ isoWorkspace, _ isoProject) any { return []map[string]any{{"email": "imp@isolation.test"}} },
		},
		{
			pattern: "POST /api/v1/projects/{id}/fields",
			method:  http.MethodPost,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/fields" },
			body:    func(_ isoWorkspace, _ isoProject) any { return map[string]any{"key": "role", "label": "Role", "field_type": "text"} },
		},
		{
			pattern: "GET /api/v1/projects/{id}/fields",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/fields" },
		},
		{
			pattern: "PATCH /api/v1/projects/{id}/fields/{fieldId}",
			method:  http.MethodPatch,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/fields/" + p.fieldID.String()
			},
			body: func(_ isoWorkspace, _ isoProject) any { return map[string]any{"label": "Pwned"} },
		},
		{
			pattern: "DELETE /api/v1/projects/{id}/fields/{fieldId}",
			method:  http.MethodDelete,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/fields/" + p.fieldID.String()
			},
		},
		{
			pattern: "GET /api/v1/projects/{id}/tags",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/tags" },
		},
		{
			pattern: "PUT /api/v1/projects/{id}/subscribers/{subscriberId}/tags",
			method:  http.MethodPut,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/subscribers/" + p.subscriberID.String() + "/tags"
			},
			body: func(_ isoWorkspace, _ isoProject) any { return map[string]any{"tags": []string{"vip"}} },
		},
		{
			pattern: "POST /api/v1/projects/{id}/newsletters",
			method:  http.MethodPost,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/newsletters" },
			body:    func(_ isoWorkspace, _ isoProject) any { return map[string]any{"name": "NL"} },
		},
		{
			pattern: "GET /api/v1/projects/{id}/newsletters",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/newsletters" },
		},
		{
			pattern: "PATCH /api/v1/projects/{id}/newsletters/{newsletterId}",
			method:  http.MethodPatch,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/newsletters/" + p.newsletterID.String()
			},
			body: func(_ isoWorkspace, _ isoProject) any { return map[string]any{"name": "Pwned"} },
		},
		{
			pattern: "DELETE /api/v1/projects/{id}/newsletters/{newsletterId}",
			method:  http.MethodDelete,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/newsletters/" + p.newsletterID.String()
			},
		},
		{
			pattern: "GET /api/v1/projects/{id}/subscribers/{subscriberId}/newsletters",
			method:  http.MethodGet,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/subscribers/" + p.subscriberID.String() + "/newsletters"
			},
		},
		{
			pattern: "PUT /api/v1/projects/{id}/subscribers/{subscriberId}/newsletters",
			method:  http.MethodPut,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/subscribers/" + p.subscriberID.String() + "/newsletters"
			},
			body: func(_ isoWorkspace, p isoProject) any {
				return map[string]any{"newsletter_ids": []string{p.newsletterID.String()}}
			},
		},
		{
			pattern: "POST /api/v1/projects/{id}/segments",
			method:  http.MethodPost,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/segments" },
			body:    func(_ isoWorkspace, _ isoProject) any { return map[string]any{"name": "Seg", "rules": map[string]any{"op": "and", "rules": []any{}}} },
		},
		{
			pattern: "GET /api/v1/projects/{id}/segments",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/segments" },
		},
		{
			pattern: "POST /api/v1/projects/{id}/segments/preview",
			method:  http.MethodPost,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/segments/preview" },
			body:    func(_ isoWorkspace, _ isoProject) any { return map[string]any{"rules": map[string]any{"op": "and", "rules": []any{}}} },
		},
		{
			pattern: "PATCH /api/v1/projects/{id}/segments/{segmentId}",
			method:  http.MethodPatch,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/segments/" + p.segmentID.String()
			},
			body: func(_ isoWorkspace, _ isoProject) any { return map[string]any{"name": "Pwned"} },
		},
		{
			pattern: "DELETE /api/v1/projects/{id}/segments/{segmentId}",
			method:  http.MethodDelete,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/segments/" + p.segmentID.String()
			},
		},
		{
			pattern: "POST /api/v1/projects/{id}/webhooks",
			method:  http.MethodPost,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/webhooks" },
			body:    func(_ isoWorkspace, _ isoProject) any { return map[string]any{"url": "https://example.com/hook", "events": []string{"email.sent"}} },
		},
		{
			pattern: "GET /api/v1/projects/{id}/webhooks",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/webhooks" },
		},
		{
			pattern: "GET /api/v1/projects/{id}/webhooks/{webhookId}",
			method:  http.MethodGet,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/webhooks/" + p.webhookID.String()
			},
		},
		{
			pattern: "PATCH /api/v1/projects/{id}/webhooks/{webhookId}",
			method:  http.MethodPatch,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/webhooks/" + p.webhookID.String()
			},
			body: func(_ isoWorkspace, _ isoProject) any { return map[string]any{"active": false} },
		},
		{
			pattern: "DELETE /api/v1/projects/{id}/webhooks/{webhookId}",
			method:  http.MethodDelete,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/webhooks/" + p.webhookID.String()
			},
		},
		{
			pattern: "GET /api/v1/projects/{id}/webhooks/{webhookId}/deliveries",
			method:  http.MethodGet,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/webhooks/" + p.webhookID.String() + "/deliveries"
			},
		},
		{
			pattern: "GET /api/v1/projects/{id}/suppressions",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/suppressions" },
		},
		{
			pattern: "POST /api/v1/projects/{id}/suppressions",
			method:  http.MethodPost,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/suppressions" },
			body:    func(_ isoWorkspace, _ isoProject) any { return map[string]any{"email": "bad@isolation.test", "reason": "manual"} },
		},
		{
			pattern: "DELETE /api/v1/projects/{id}/suppressions/{suppressionId}",
			method:  http.MethodDelete,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/suppressions/" + p.suppressionID.String()
			},
		},
		{
			pattern: "POST /api/v1/projects/{id}/keys",
			method:  http.MethodPost,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/keys" },
			body:    func(_ isoWorkspace, _ isoProject) any { return map[string]any{"name": "stolen"} },
		},
		{
			pattern: "GET /api/v1/projects/{id}/keys",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/keys" },
		},
		{
			pattern: "PATCH /api/v1/projects/{id}/keys/{keyId}",
			method:  http.MethodPatch,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/keys/" + p.apiKeyID.String()
			},
			body: func(_ isoWorkspace, _ isoProject) any { return map[string]any{"scopes": []string{"send"}} },
		},
		{
			pattern: "DELETE /api/v1/projects/{id}/keys/{keyId}",
			method:  http.MethodDelete,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/keys/" + p.apiKeyID.String()
			},
		},
		{
			pattern: "POST /api/v1/projects/{id}/templates",
			method:  http.MethodPost,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/templates" },
			body:    func(_ isoWorkspace, _ isoProject) any { return map[string]any{"name": "T", "subject": "S", "html_body": "<p>x</p>"} },
		},
		{
			pattern: "GET /api/v1/projects/{id}/templates",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/templates" },
		},
		{
			pattern: "GET /api/v1/projects/{id}/templates/library",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/templates/library" },
		},
		{
			pattern: "POST /api/v1/projects/{id}/templates/library/{libraryId}/use",
			method:  http.MethodPost,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/templates/library/welcome/use" },
		},
		{
			pattern: "GET /api/v1/projects/{id}/templates/{templateId}",
			method:  http.MethodGet,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/templates/" + p.templateID.String()
			},
		},
		{
			pattern: "PUT /api/v1/projects/{id}/templates/{templateId}",
			method:  http.MethodPut,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/templates/" + p.templateID.String()
			},
			body: func(_ isoWorkspace, _ isoProject) any { return map[string]any{"name": "Pwned", "subject": "S", "html_body": "<p>x</p>"} },
		},
		{
			pattern: "DELETE /api/v1/projects/{id}/templates/{templateId}",
			method:  http.MethodDelete,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/templates/" + p.templateID.String()
			},
		},
		{
			pattern: "POST /api/v1/projects/{id}/campaigns",
			method:  http.MethodPost,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/campaigns" },
			body:    func(_ isoWorkspace, p isoProject) any { return map[string]any{"name": "C", "template_id": p.templateID.String()} },
		},
		{
			pattern: "GET /api/v1/projects/{id}/campaigns",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/campaigns" },
		},
		{
			pattern: "PATCH /api/v1/projects/{id}/campaigns/{campaignId}",
			method:  http.MethodPatch,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/campaigns/" + p.campaignID.String()
			},
			body: func(_ isoWorkspace, _ isoProject) any { return map[string]any{"name": "Pwned"} },
		},
		{
			pattern: "DELETE /api/v1/projects/{id}/campaigns/{campaignId}",
			method:  http.MethodDelete,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/campaigns/" + p.campaignID.String()
			},
		},
		{
			pattern: "POST /api/v1/projects/{id}/smtp/test",
			method:  http.MethodPost,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/smtp/test" },
		},
		{
			pattern: "POST /api/v1/projects/{id}/send",
			method:  http.MethodPost,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/send" },
			body: func(_ isoWorkspace, p isoProject) any {
				return map[string]any{"to": p.subscriberRef, "template_id": p.templateID.String()}
			},
		},
		{
			pattern: "POST /api/v1/projects/{id}/broadcast",
			method:  http.MethodPost,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/broadcast" },
			body:    func(_ isoWorkspace, p isoProject) any { return map[string]any{"template_id": p.templateID.String()} },
		},
		{
			pattern: "POST /api/v1/projects/{id}/send/batch",
			method:  http.MethodPost,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/send/batch" },
			body: func(_ isoWorkspace, p isoProject) any {
				return map[string]any{"template_id": p.templateID.String(), "recipients": []map[string]any{{"to": p.subscriberRef}}}
			},
		},
		{
			pattern: "GET /api/v1/projects/{id}/logs",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/logs" },
		},
		{
			pattern: "GET /api/v1/projects/{id}/logs/export.csv",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/logs/export.csv" },
		},
		{
			pattern: "GET /api/v1/projects/{id}/logs/{logId}",
			method:  http.MethodGet,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/logs/" + p.logID.String()
			},
		},
		{
			pattern: "GET /api/v1/projects/{id}/broadcasts",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/broadcasts" },
		},
		{
			pattern: "GET /api/v1/projects/{id}/stats",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/stats" },
		},
		{
			pattern: "GET /api/v1/projects/{id}/analytics/overview",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/analytics/overview" },
		},
		{
			pattern: "GET /api/v1/projects/{id}/analytics/campaigns",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/analytics/campaigns" },
		},
		{
			pattern: "GET /api/v1/projects/{id}/analytics/campaigns/{broadcastId}",
			method:  http.MethodGet,
			path: func(_ isoWorkspace, p isoProject) string {
				return "/api/v1/projects/" + p.id.String() + "/analytics/campaigns/" + p.broadcastID.String()
			},
		},
		{
			pattern: "GET /api/v1/projects/{id}/analytics/audience",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/analytics/audience" },
		},
		{
			pattern: "GET /api/v1/projects/{id}/analytics/engagement",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/analytics/engagement" },
		},
		{
			pattern: "GET /api/v1/projects/{id}/analytics/export",
			method:  http.MethodGet,
			path:    func(_ isoWorkspace, p isoProject) string { return "/api/v1/projects/" + p.id.String() + "/analytics/export" },
		},
	}
}

var publicAndGlobalRoutes = map[string]bool{
	"GET /.well-known/security.txt":         true,
	"GET /security.txt":                     true,
	"GET /api/v1/setup/status":              true,
	"POST /api/v1/setup":                    true,
	"GET /api/v1/me":                        true,
	"POST /api/v1/me/password":              true,
	"POST /api/v1/me/2fa/setup":             true,
	"POST /api/v1/me/2fa/verify":            true,
	"POST /api/v1/me/2fa/disable":           true,
	"POST /api/v1/me/2fa/recovery-codes":    true,
	"POST /api/v1/auth/login":                 true,
	"POST /api/v1/auth/2fa":                   true,
	"GET /api/v1/auth/password-reset/status":  true,
	"POST /api/v1/auth/forgot-password":       true,
	"POST /api/v1/auth/reset-password":        true,
	"POST /api/v1/auth/refresh":               true,
	"POST /api/v1/auth/logout":              true,
	"POST /api/v1/workspaces":               true,
	"GET /api/v1/workspaces":                true,
	"POST /api/v1/projects":                 true,
	"GET /api/v1/projects":                  true,
	"GET /api/v1/instance/settings":         true,
	"PATCH /api/v1/instance/settings":       true,
	"GET /api/v1/version":                   true,
	"GET /api/v1/update/auto-status":        true,
	"POST /api/v1/update/trigger":           true,
	"POST /webhooks/bounces/{projectId}":    true,
	"POST /webhooks/complaints/{projectId}": true,
	"GET /unsubscribe/{id}/{subscriberId}":  true,
	"POST /unsubscribe/{id}/{subscriberId}": true,
	"GET /t/{logId}":                        true,
	"GET /c/{logId}/{payload}":              true,
	"POST /api/v1/projects/{id}/waitlist":   true,
	"OPTIONS /api/v1/projects/{id}/waitlist": true,
}

func TestIsolationRouteCoverage(t *testing.T) {
	f := newIsolationFixture(t)

	covered := make(map[string]bool)
	for _, tc := range crossTenantRouteCases() {
		covered[tc.pattern] = true
	}

	for _, route := range f.app.RegisteredRoutes() {
		if !covered[route] && !publicAndGlobalRoutes[route] {
			t.Errorf("uncovered route registered on router: %s (add it to crossTenantRouteCases or publicAndGlobalRoutes)", route)
		}
	}
}

func TestIsolationCrossWorkspaceAndProject(t *testing.T) {
	f := newIsolationFixture(t)

	for _, tc := range crossTenantRouteCases() {
		t.Run("cross_workspace_"+tc.pattern, func(t *testing.T) {
			var body any
			if tc.body != nil {
				body = tc.body(f.wsB, f.wsB.p1)
			}
			rr := f.doAsUser(f.wsA.owner, tc.method, tc.path(f.wsB, f.wsB.p1), body)
			if rr.Code != http.StatusForbidden && rr.Code != http.StatusNotFound {
				t.Fatalf("%s as wsA.owner against wsB returned %d (body: %s), want 403 or 404",
					tc.pattern, rr.Code, strings.TrimSpace(rr.Body.String()))
			}
		})
	}

	t.Run("create_project_in_other_workspace_rejected", func(t *testing.T) {
		rr := f.doAsUser(f.wsA.owner, http.MethodPost, "/api/v1/projects", map[string]any{
			"name":         "Intruder Project",
			"workspace_id": f.wsB.id.String(),
		})
		if rr.Code != http.StatusForbidden && rr.Code != http.StatusNotFound {
			t.Fatalf("POST /api/v1/projects in wsB as wsA.owner = %d (%s), want 403 or 404", rr.Code, rr.Body.String())
		}
	})

	t.Run("list_workspaces_and_projects_no_bleed", func(t *testing.T) {
		rr := f.doAsUser(f.wsA.owner, http.MethodGet, "/api/v1/workspaces", nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/workspaces = %d", rr.Code)
		}
		if strings.Contains(rr.Body.String(), f.wsB.id.String()) {
			t.Fatalf("wsB id leaked in wsA workspace list")
		}

		rr = f.doAsUser(f.wsA.owner, http.MethodGet, "/api/v1/projects", nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/projects = %d", rr.Code)
		}
		if strings.Contains(rr.Body.String(), f.wsB.p1.id.String()) || strings.Contains(rr.Body.String(), f.wsB.p2.id.String()) {
			t.Fatalf("wsB project leaked in wsA project list")
		}
	})

	t.Run("list_project_resources_no_bleed", func(t *testing.T) {
		endpoints := []string{
			"subscribers", "fields", "newsletters", "segments",
			"webhooks", "suppressions", "keys", "templates",
			"campaigns", "logs", "broadcasts",
		}
		forbiddenIDs := []string{
			f.wsA.p2.subscriberID.String(), f.wsA.p2.templateID.String(), f.wsA.p2.webhookID.String(),
			f.wsB.p1.subscriberID.String(), f.wsB.p1.templateID.String(), f.wsB.p1.webhookID.String(),
		}
		for _, ep := range endpoints {
			rr := f.doAsUser(f.wsA.owner, http.MethodGet, "/api/v1/projects/"+f.wsA.p1.id.String()+"/"+ep, nil)
			if rr.Code != http.StatusOK {
				t.Fatalf("GET %s = %d (%s)", ep, rr.Code, rr.Body.String())
			}
			body := rr.Body.String()
			for _, id := range forbiddenIDs {
				if strings.Contains(body, id) {
					t.Errorf("GET /projects/p1/%s leaked resource id %s", ep, id)
				}
			}
		}
	})

	t.Run("same_workspace_cross_project_resource_ids", func(t *testing.T) {
		p1 := f.wsA.p1.id.String()
		p2 := f.wsA.p2

		cases := []struct {
			name   string
			method string
			path   string
			body   any
		}{
			{"get_webhook", http.MethodGet, "/api/v1/projects/" + p1 + "/webhooks/" + p2.webhookID.String(), nil},
			{"patch_webhook", http.MethodPatch, "/api/v1/projects/" + p1 + "/webhooks/" + p2.webhookID.String(), map[string]any{"active": false}},
			{"get_template", http.MethodGet, "/api/v1/projects/" + p1 + "/templates/" + p2.templateID.String(), nil},
			{"put_template", http.MethodPut, "/api/v1/projects/" + p1 + "/templates/" + p2.templateID.String(), map[string]any{"name": "X", "subject": "S", "html_body": "<p>x</p>"}},
			{"patch_campaign", http.MethodPatch, "/api/v1/projects/" + p1 + "/campaigns/" + p2.campaignID.String(), map[string]any{"name": "X"}},
			{"get_log", http.MethodGet, "/api/v1/projects/" + p1 + "/logs/" + p2.logID.String(), nil},
			{"patch_segment", http.MethodPatch, "/api/v1/projects/" + p1 + "/segments/" + p2.segmentID.String(), map[string]any{"name": "X"}},
			{"patch_newsletter", http.MethodPatch, "/api/v1/projects/" + p1 + "/newsletters/" + p2.newsletterID.String(), map[string]any{"name": "X"}},
			{"patch_field", http.MethodPatch, "/api/v1/projects/" + p1 + "/fields/" + p2.fieldID.String(), map[string]any{"label": "X"}},
			{"patch_subscriber", http.MethodPatch, "/api/v1/projects/" + p1 + "/subscribers/" + p2.subscriberID.String(), map[string]any{"status": "unsubscribed"}},
		}

		for _, tc := range cases {
			rr := f.doAsUser(f.wsA.owner, tc.method, tc.path, tc.body)
			if rr.Code >= 200 && rr.Code < 300 {
				t.Errorf("%s succeeded with %d against p2 resource under p1 URL", tc.name, rr.Code)
			}
		}

		sub, err := f.app.queries.GetSubscriberByID(context.Background(), db.GetSubscriberByIDParams{
			ID:        p2.subscriberID,
			ProjectID: p2.id,
		})
		if err != nil || sub.Status != "active" {
			t.Fatalf("wsA.p2 subscriber mutated: err=%v status=%s", err, sub.Status)
		}
	})

	t.Run("api_key_cross_project_rejected", func(t *testing.T) {
		targets := []isoProject{f.wsA.p2, f.wsB.p1}
		for _, target := range targets {
			for _, tc := range []struct {
				method string
				suffix string
				body   any
			}{
				{http.MethodGet, "/stats", nil},
				{http.MethodPost, "/send", map[string]any{"to": target.subscriberRef, "template_id": target.templateID.String()}},
				{http.MethodPost, "/broadcast", map[string]any{"template_id": target.templateID.String()}},
				{http.MethodPost, "/send/batch", map[string]any{"template_id": target.templateID.String(), "recipients": []map[string]any{{"to": target.subscriberRef}}}},
				{http.MethodPost, "/subscribers/import", []map[string]any{{"email": "stolen@isolation.test"}}},
			} {
				rr := f.doAsAPIKey(f.wsA.p1.apiKey, tc.method, "/api/v1/projects/"+target.id.String()+tc.suffix, tc.body)
				if rr.Code != http.StatusForbidden {
					t.Errorf("API key p1 -> %s %s on %s = %d, want 403", tc.method, tc.suffix, target.name, rr.Code)
				}
			}
		}
	})

	t.Run("public_token_endpoints_cross_project_rejected", func(t *testing.T) {
		rr := f.doAsUser(isoUser{}, http.MethodPost,
			"/webhooks/bounces/"+f.wsB.p1.id.String()+"?token="+f.wsA.p1.bounceToken,
			map[string]any{"email": f.wsB.p1.subscriberRef, "reason": "hard bounce"})
		if rr.Code != http.StatusUnauthorized {
			t.Errorf("bounce webhook with wsA token on wsB = %d, want 401", rr.Code)
		}

		rr = f.doAsUser(isoUser{}, http.MethodPost,
			"/webhooks/complaints/"+f.wsB.p1.id.String()+"?token="+f.wsA.p1.bounceToken,
			map[string]any{"email": f.wsB.p1.subscriberRef})
		if rr.Code != http.StatusUnauthorized {
			t.Errorf("complaint webhook with wsA token on wsB = %d, want 401", rr.Code)
		}

		rr = f.doAsUser(isoUser{}, http.MethodPost,
			"/unsubscribe/"+f.wsA.p1.id.String()+"/"+f.wsB.p1.subscriberID.String(), nil)
		if rr.Code >= 200 && rr.Code < 300 {
			t.Errorf("cross-project POST /unsubscribe returned %d, want error", rr.Code)
		}

		rr = f.doAsUser(isoUser{}, http.MethodGet,
			"/c/"+f.wsB.p1.logID.String()+"/tampered-payload", nil)
		if rr.Code != http.StatusBadRequest && rr.Code != http.StatusNotFound {
			t.Errorf("tampered click tracking returned %d, want 400 or 404", rr.Code)
		}

		sub, err := f.app.queries.GetSubscriberByID(context.Background(), db.GetSubscriberByIDParams{
			ID:        f.wsB.p1.subscriberID,
			ProjectID: f.wsB.p1.id,
		})
		if err != nil || sub.Status != "active" {
			t.Fatalf("wsB.p1 subscriber mutated after public endpoint attacks: err=%v status=%s", err, sub.Status)
		}
	})

	ctx := context.Background()
	wsBProj, err := f.app.queries.GetProjectByID(ctx, db.GetProjectByIDParams{
		ID:     f.wsB.p1.id,
		UserID: f.wsB.owner.id,
	})
	if err != nil || wsBProj.Name != f.wsB.p1.name {
		t.Fatalf("wsB.p1 was altered after cross-workspace tests: err=%v name=%q", err, wsBProj.Name)
	}
}

func TestIsolationRoleMatrix(t *testing.T) {
	f := newIsolationFixture(t)
	ws := f.wsA
	p := ws.p1

	type matrixCheck struct {
		name      string
		method    string
		path      string
		body      any
		allowRole map[string]bool
	}

	checks := []matrixCheck{
		{
			name:      "read_project",
			method:    http.MethodGet,
			path:      "/api/v1/projects/" + p.id.String(),
			allowRole: map[string]bool{"owner": true, "admin": true, "developer": true, "viewer": true},
		},
		{
			name:      "update_project_settings",
			method:    http.MethodPut,
			path:      "/api/v1/projects/" + p.id.String(),
			body:      map[string]any{"name": p.name, "description": "updated"},
			allowRole: map[string]bool{"owner": true, "admin": true},
		},
		{
			name:      "create_template",
			method:    http.MethodPost,
			path:      "/api/v1/projects/" + p.id.String() + "/templates",
			body:      map[string]any{"name": "Role Tpl", "subject": "Hi", "html_body": "<p>Hi</p>"},
			allowRole: map[string]bool{"owner": true, "admin": true},
		},
		{
			name:      "create_subscriber",
			method:    http.MethodPost,
			path:      "/api/v1/projects/" + p.id.String() + "/subscribers",
			body:      map[string]any{"email": "role-test-" + uuid.NewString()[:6] + "@isolation.test"},
			allowRole: map[string]bool{"owner": true, "admin": true},
		},
		{
			name:      "create_webhook",
			method:    http.MethodPost,
			path:      "/api/v1/projects/" + p.id.String() + "/webhooks",
			body:      map[string]any{"url": "http://127.0.0.1/blocked", "events": []string{"email.sent"}},
			allowRole: map[string]bool{"owner": true, "admin": true},
		},
		{
			name:      "create_api_key",
			method:    http.MethodPost,
			path:      "/api/v1/projects/" + p.id.String() + "/keys",
			body:      map[string]any{"name": "role-key"},
			allowRole: map[string]bool{"owner": true, "admin": true},
		},
		{
			name:      "add_suppression",
			method:    http.MethodPost,
			path:      "/api/v1/projects/" + p.id.String() + "/suppressions",
			body:      map[string]any{"email": "role-sup-" + uuid.NewString()[:6] + "@isolation.test", "reason": "manual"},
			allowRole: map[string]bool{"owner": true, "admin": true},
		},
		{
			name:      "create_campaign",
			method:    http.MethodPost,
			path:      "/api/v1/projects/" + p.id.String() + "/campaigns",
			body:      map[string]any{"name": "Role Camp", "template_id": p.templateID.String(), "scheduled_at": time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)},
			allowRole: map[string]bool{"owner": true, "admin": true},
		},
		{
			name:      "send_transactional",
			method:    http.MethodPost,
			path:      "/api/v1/projects/" + p.id.String() + "/send",
			body:      map[string]any{"to": p.subscriberRef, "template_id": p.templateID.String()},
			allowRole: map[string]bool{"owner": true, "admin": true, "developer": true},
		},
		{
			name:      "broadcast",
			method:    http.MethodPost,
			path:      "/api/v1/projects/" + p.id.String() + "/broadcast",
			body:      map[string]any{"template_id": p.templateID.String()},
			allowRole: map[string]bool{"owner": true, "admin": true},
		},
		{
			name:      "add_workspace_member",
			method:    http.MethodPost,
			path:      "/api/v1/workspaces/" + ws.id.String() + "/members",
			body:      map[string]any{"email": "nonexistent@isolation.test", "role": "viewer"},
			allowRole: map[string]bool{"owner": true},
		},
		{
			name:      "instance_settings_get",
			method:    http.MethodGet,
			path:      "/api/v1/instance/settings",
			allowRole: map[string]bool{"owner": true},
		},
	}

	users := []struct {
		role string
		user isoUser
	}{
		{"viewer", ws.viewer},
		{"developer", ws.developer},
		{"admin", ws.admin},
		{"owner", ws.owner},
	}

	for _, c := range checks {
		for _, u := range users {
			t.Run(c.name+"_"+u.role, func(t *testing.T) {
				rr := f.doAsUser(u.user, c.method, c.path, c.body)
				allowed := c.allowRole[u.role]
				if !allowed {
					if rr.Code != http.StatusForbidden {
						t.Errorf("%s as %s = %d (%s), want 403", c.name, u.role, rr.Code, strings.TrimSpace(rr.Body.String()))
					}
					return
				}
				if rr.Code == http.StatusForbidden || rr.Code == http.StatusUnauthorized {
					t.Errorf("%s as %s = %d (%s), expected role to be permitted", c.name, u.role, rr.Code, strings.TrimSpace(rr.Body.String()))
				}
			})
		}
	}
}

func TestIsolationAPIKeyScopes(t *testing.T) {
	f := newIsolationFixture(t)
	p := f.wsA.p1
	apiKeySvc := service.NewAPIKeyService(f.app.queries)

	sendOnly, err := apiKeySvc.Create(context.Background(), p.id.String(), "send-only", service.ScopeSend)
	if err != nil {
		t.Fatalf("create send-only key: %v", err)
	}

	rr := f.doAsAPIKey(sendOnly.Key, http.MethodGet, "/api/v1/projects/"+p.id.String()+"/stats", nil)
	if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "this key lacks the stats:read scope") {
		t.Fatalf("send-only GET /stats = %d %s, want 403 lacks stats:read", rr.Code, rr.Body.String())
	}

	rr = f.doAsAPIKey(sendOnly.Key, http.MethodGet, "/api/v1/projects/"+p.id.String()+"/templates", nil)
	if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "this key lacks the templates:read scope") {
		t.Fatalf("send-only GET /templates = %d %s, want 403 lacks templates:read", rr.Code, rr.Body.String())
	}

	rr = f.doAsAPIKey(sendOnly.Key, http.MethodPost, "/api/v1/projects/"+p.id.String()+"/broadcast", map[string]any{"template_id": p.templateID.String()})
	if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "this key lacks the broadcast scope") {
		t.Fatalf("send-only POST /broadcast = %d %s, want 403 lacks broadcast", rr.Code, rr.Body.String())
	}

	readOnly, err := apiKeySvc.Create(context.Background(), p.id.String(), "read-only",
		service.ScopeStatsRead,
		service.ScopeSubscribersRead,
		service.ScopeTemplatesRead,
		service.ScopeSegmentsRead,
		service.ScopeWebhooksRead,
		service.ScopeCampaignsRead,
		service.ScopeSuppressionsRead,
	)
	if err != nil {
		t.Fatalf("create read-only key: %v", err)
	}

	for _, suffix := range []string{
		"/stats",
		"/subscribers",
		"/tags",
		"/fields",
		"/newsletters",
		"/templates",
		"/segments",
		"/webhooks",
		"/campaigns",
		"/suppressions",
	} {
		rr = f.doAsAPIKey(readOnly.Key, http.MethodGet, "/api/v1/projects/"+p.id.String()+suffix, nil)
		if rr.Code != http.StatusOK {
			t.Errorf("read-only GET %s = %d (%s), want 200", suffix, rr.Code, strings.TrimSpace(rr.Body.String()))
		}
	}

	rr = f.doAsAPIKey(readOnly.Key, http.MethodPost, "/api/v1/projects/"+p.id.String()+"/templates", map[string]any{
		"name": "Blocked", "subject": "S", "html_body": "<p>x</p>",
	})
	if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "this key lacks the templates:write scope") {
		t.Errorf("read-only POST /templates = %d %s, want 403 lacks templates:write", rr.Code, rr.Body.String())
	}

	fullKey, err := apiKeySvc.Create(context.Background(), p.id.String(), "full", service.AllAPIKeyScopes...)
	if err != nil {
		t.Fatalf("create full key: %v", err)
	}

	rr = f.doAsAPIKey(fullKey.Key, http.MethodPost, "/api/v1/projects/"+p.id.String()+"/templates", map[string]any{
		"name": "API Template", "subject": "Hello", "html_body": "<p>Hi</p>",
	})
	if rr.Code != http.StatusCreated {
		t.Errorf("full key POST /templates = %d (%s), want 201", rr.Code, rr.Body.String())
	}

	rr = f.doAsAPIKey(fullKey.Key, http.MethodPost, "/api/v1/projects/"+p.id.String()+"/suppressions", map[string]any{
		"emails": []string{"scoped-sup@isolation.test"}, "reason": "manual",
	})
	if rr.Code != http.StatusOK {
		t.Errorf("full key POST /suppressions = %d (%s), want 200", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPatch, "/api/v1/projects/"+p.id.String()+"/keys/"+sendOnly.APIKey.ID.String(), map[string]any{
		"scopes": []string{service.ScopeSend, service.ScopeStatsRead},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("PATCH /keys/{id} scopes = %d (%s), want 200", rr.Code, rr.Body.String())
	}

	rr = f.doAsAPIKey(sendOnly.Key, http.MethodGet, "/api/v1/projects/"+p.id.String()+"/stats", nil)
	if rr.Code != http.StatusOK {
		t.Errorf("updated key GET /stats = %d (%s), want 200", rr.Code, rr.Body.String())
	}
}
