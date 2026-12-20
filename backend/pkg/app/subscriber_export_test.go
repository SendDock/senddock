package app

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/senddock/senddock/internal/db"
)

func TestSubscriberPatchName(t *testing.T) {
	f := newIsolationFixture(t)
	p := f.wsA.p1
	endpoint := fmt.Sprintf("/api/v1/projects/%s/subscribers/%s", p.id, p.subscriberID)

	rr := f.doAsUser(f.wsA.owner, http.MethodPatch, endpoint, map[string]any{})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("empty patch: expected 400, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPatch, endpoint, map[string]any{
		"name": "  Ada Lovelace  ",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("name-only patch: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var res struct {
		Name   string         `json:"name"`
		Email  string         `json:"email"`
		Status string         `json:"status"`
		Fields map[string]any `json:"fields"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode name-only response: %v", err)
	}
	if res.Name != "Ada Lovelace" {
		t.Fatalf("expected trimmed name 'Ada Lovelace', got %q", res.Name)
	}
	if res.Email != p.subscriberRef {
		t.Fatalf("expected email %q preserved, got %q", p.subscriberRef, res.Email)
	}
	if res.Status != "active" {
		t.Fatalf("expected status 'active' preserved, got %q", res.Status)
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPatch, endpoint, map[string]any{
		"name":   "Grace Hopper",
		"status": "unsubscribed",
		"fields": map[string]any{"company": "Navy"},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("combined patch: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode combined response: %v", err)
	}
	if res.Name != "Grace Hopper" || res.Status != "unsubscribed" || res.Email != p.subscriberRef {
		t.Fatalf("unexpected combined patch result: %+v", res)
	}
	if res.Fields["company"] != "Navy" {
		t.Fatalf("expected fields.company='Navy', got %v", res.Fields["company"])
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPatch, endpoint, map[string]any{
		"name":   "Should Not Persist",
		"status": "invalid_status",
	})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("invalid status patch: expected 400, got %d (%s)", rr.Code, rr.Body.String())
	}
	var currentName string
	if err := f.app.conn.QueryRowContext(context.Background(), `SELECT name FROM subscribers WHERE id = $1`, p.subscriberID).Scan(&currentName); err != nil {
		t.Fatalf("query subscriber name: %v", err)
	}
	if currentName != "Grace Hopper" {
		t.Fatalf("expected failed patch not to mutate name, got %q", currentName)
	}
}

func TestAnalyticsExportFilters(t *testing.T) {
	f := newIsolationFixture(t)
	ctx := context.Background()
	p := f.wsA.p1

	oldTime := time.Now().UTC().Add(-72 * time.Hour)
	if _, err := f.app.conn.ExecContext(ctx, `UPDATE broadcasts SET started_at = $1 WHERE id = $2`, oldTime, p.broadcastID); err != nil {
		t.Fatalf("update seeded broadcast started_at: %v", err)
	}

	recentBC, err := f.app.queries.CreateBroadcast(ctx, db.CreateBroadcastParams{
		ProjectID:       p.id,
		TemplateID:      p.templateID,
		Subject:         "Newsletter Recent Broadcast",
		Variables:       json.RawMessage(`{}`),
		HtmlFields:      json.RawMessage(`[]`),
		TotalRecipients: 1,
		NewsletterID:    uuid.NullUUID{UUID: p.newsletterID, Valid: true},
	})
	if err != nil {
		t.Fatalf("CreateBroadcast: %v", err)
	}
	recentTime := time.Now().UTC().Add(-2 * time.Hour)
	if _, err := f.app.conn.ExecContext(ctx, `UPDATE broadcasts SET started_at = $1 WHERE id = $2`, recentTime, recentBC.ID); err != nil {
		t.Fatalf("update recent broadcast started_at: %v", err)
	}

	baseURL := fmt.Sprintf("/api/v1/projects/%s/analytics/export", p.id)

	parseIDs := func(body string) []string {
		recs, err := csv.NewReader(strings.NewReader(body)).ReadAll()
		if err != nil {
			t.Fatalf("parse csv: %v\n%s", err, body)
		}
		if len(recs) < 1 {
			t.Fatalf("expected csv header row")
		}
		ids := make([]string, 0, len(recs)-1)
		for _, row := range recs[1:] {
			ids = append(ids, row[0])
		}
		return ids
	}

	rr := f.doAsUser(f.wsA.owner, http.MethodGet, baseURL, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("unfiltered export: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	allIDs := parseIDs(rr.Body.String())
	if len(allIDs) != 2 {
		t.Fatalf("unfiltered export: expected 2 rows, got %d (%v)", len(allIDs), allIDs)
	}

	fromParam := url.QueryEscape(time.Now().UTC().Add(-12 * time.Hour).Format(time.RFC3339))
	toParam := url.QueryEscape(time.Now().UTC().Add(1 * time.Hour).Format(time.RFC3339))
	rr = f.doAsUser(f.wsA.owner, http.MethodGet, baseURL+"?from="+fromParam+"&to="+toParam, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("window export: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	windowIDs := parseIDs(rr.Body.String())
	if len(windowIDs) != 1 || windowIDs[0] != recentBC.ID.String() {
		t.Fatalf("window export: expected [%s], got %v", recentBC.ID, windowIDs)
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodGet, baseURL+"?newsletter_id="+p.newsletterID.String(), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("newsletter export: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	nlIDs := parseIDs(rr.Body.String())
	if len(nlIDs) != 1 || nlIDs[0] != recentBC.ID.String() {
		t.Fatalf("newsletter export: expected [%s], got %v", recentBC.ID, nlIDs)
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodGet, baseURL+"?newsletter_id=not-a-uuid", nil)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("invalid newsletter_id export: expected 400, got %d (%s)", rr.Code, rr.Body.String())
	}
}
