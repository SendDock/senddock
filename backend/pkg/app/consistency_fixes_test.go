package app

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/senddock/senddock/internal/db"
)

func TestSMTPUpdatePreservesPassword(t *testing.T) {
	f := newIsolationFixture(t)
	p := f.wsA.p1
	endpoint := fmt.Sprintf("/api/v1/projects/%s/smtp", p.id)

	rr := f.doAsUser(f.wsA.owner, http.MethodPut, endpoint, map[string]any{
		"smtp_host": "93.184.216.34",
		"smtp_port": 587,
		"smtp_user": "mailer@example.com",
	})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("first save without password: expected 400, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPut, endpoint, map[string]any{
		"smtp_host":     "93.184.216.34",
		"smtp_port":     -5,
		"smtp_user":     "mailer@example.com",
		"smtp_password": "initial-secret-pass",
	})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("negative smtp port: expected 400, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPut, endpoint, map[string]any{
		"smtp_host":     "93.184.216.34",
		"smtp_port":     99999,
		"smtp_user":     "mailer@example.com",
		"smtp_password": "initial-secret-pass",
	})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("out-of-range smtp port: expected 400, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPut, endpoint, map[string]any{
		"smtp_host":               "93.184.216.34",
		"smtp_port":               587,
		"smtp_user":               "mailer@example.com",
		"smtp_password":           "initial-secret-pass",
		"from_name":               "Acme",
		"from_email":              "hello@example.com",
		"smtp_allow_insecure_tls": false,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("initial save: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}

	var storedBefore string
	if err := f.app.conn.QueryRowContext(context.Background(), `SELECT smtp_password_encrypted FROM projects WHERE id = $1`, p.id).Scan(&storedBefore); err != nil || storedBefore == "" {
		t.Fatalf("expected encrypted smtp password stored, got %q (%v)", storedBefore, err)
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPut, endpoint, map[string]any{
		"smtp_host":               "93.184.216.34",
		"smtp_port":               465,
		"smtp_user":               "mailer@example.com",
		"smtp_password":           "",
		"from_name":               "Acme Updated",
		"from_email":              "hello@example.com",
		"smtp_allow_insecure_tls": true,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("update without password: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}

	var storedAfter string
	var portAfter int32
	var insecureAfter bool
	if err := f.app.conn.QueryRowContext(context.Background(), `SELECT smtp_password_encrypted, smtp_port, smtp_allow_insecure_tls FROM projects WHERE id = $1`, p.id).Scan(&storedAfter, &portAfter, &insecureAfter); err != nil {
		t.Fatalf("query updated smtp: %v", err)
	}
	if storedAfter != storedBefore {
		t.Fatalf("expected stored smtp password preserved")
	}
	if portAfter != 465 || !insecureAfter {
		t.Fatalf("expected port=465 and allow_insecure_tls=true, got %d / %v", portAfter, insecureAfter)
	}
}

func TestBounceIMAPUpdateReturnsFullConfig(t *testing.T) {
	f := newIsolationFixture(t)
	p := f.wsA.p1
	endpoint := fmt.Sprintf("/api/v1/projects/%s/bounce-imap", p.id)

	rr := f.doAsUser(f.wsA.owner, http.MethodPut, endpoint, map[string]any{
		"enabled": true,
		"host":    "93.184.216.34",
		"port":    993,
		"user":    "bounces@example.com",
	})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("enable bounce-imap without password: expected 400, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPut, endpoint, map[string]any{
		"enabled": false,
		"port":    99999,
	})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("out-of-range bounce-imap port: expected 400, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPut, endpoint, map[string]any{
		"enabled":  true,
		"host":     "93.184.216.34",
		"port":     993,
		"user":     "bounces@example.com",
		"password": "imap-secret-password",
		"folder":   "Bounces",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("put bounce-imap: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var res struct {
		Enabled     bool   `json:"enabled"`
		Host        string `json:"host"`
		Port        int32  `json:"port"`
		User        string `json:"user"`
		Folder      string `json:"folder"`
		PasswordSet bool   `json:"password_set"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode bounce-imap response: %v", err)
	}
	if !res.Enabled || res.Host != "93.184.216.34" || res.Port != 993 || res.User != "bounces@example.com" || res.Folder != "Bounces" || !res.PasswordSet {
		t.Fatalf("unexpected bounce-imap response: %+v", res)
	}
}

func TestBounceWebhookBatchAndSingle(t *testing.T) {
	f := newIsolationFixture(t)
	p := f.wsA.p1
	path := fmt.Sprintf("/webhooks/bounces/%s?token=%s", p.id, p.bounceToken)

	postRaw := func(payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(payload))
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		f.app.Mux().ServeHTTP(rr, req)
		return rr
	}

	rr := postRaw(`{"email":"single-bounce@example.com","reason":"550 no such user"}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("single bounce: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var singleRes map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &singleRes); err != nil || singleRes["email"] != "single-bounce@example.com" {
		t.Fatalf("unexpected single bounce response: %s", rr.Body.String())
	}

	rr = postRaw(`[{"email":"batch1@example.com","type":"permanent"},{"email":"batch2@example.com","reason":"550 invalid"}]`)
	if rr.Code != http.StatusOK {
		t.Fatalf("batch bounce: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var batchRes struct {
		Status   string   `json:"status"`
		Accepted int      `json:"accepted"`
		Emails   []string `json:"emails"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &batchRes); err != nil {
		t.Fatalf("decode batch bounce response: %v", err)
	}
	if batchRes.Status != "accepted" || batchRes.Accepted != 2 || len(batchRes.Emails) != 2 {
		t.Fatalf("unexpected batch bounce response: %+v", batchRes)
	}

	var count int
	if err := f.app.conn.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM suppressions WHERE project_id = $1 AND email_normalized IN ('single-bounce@example.com', 'batch1@example.com', 'batch2@example.com')`, p.id).Scan(&count); err != nil || count != 3 {
		t.Fatalf("expected 3 suppressed addresses, got %d (%v)", count, err)
	}
}

func TestCampaignDeleteBlocksSending(t *testing.T) {
	f := newIsolationFixture(t)
	ctx := context.Background()
	p := f.wsA.p1
	endpoint := fmt.Sprintf("/api/v1/projects/%s/campaigns/%s", p.id, p.campaignID)

	if _, err := f.app.conn.ExecContext(ctx, `UPDATE campaigns SET status = 'sending' WHERE id = $1`, p.campaignID); err != nil {
		t.Fatalf("mark campaign sending: %v", err)
	}

	rr := f.doAsUser(f.wsA.owner, http.MethodDelete, endpoint, nil)
	if rr.Code != http.StatusConflict {
		t.Fatalf("delete sending campaign: expected 409, got %d (%s)", rr.Code, rr.Body.String())
	}

	if _, err := f.app.conn.ExecContext(ctx, `UPDATE campaigns SET status = 'sent' WHERE id = $1`, p.campaignID); err != nil {
		t.Fatalf("mark campaign sent: %v", err)
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodDelete, endpoint, nil)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("delete sent campaign: expected 204, got %d (%s)", rr.Code, rr.Body.String())
	}
}

func TestAnalyticsSegmentFilterAcrossTabs(t *testing.T) {
	f := newIsolationFixture(t)
	ctx := context.Background()
	p := f.wsA.p1

	vipSub, err := f.app.queries.CreateSubscriber(ctx, db.CreateSubscriberParams{
		ProjectID: p.id,
		Email:     "vip-seg@isolation.test",
		Name:      "VIP User",
		Status:    "active",
		Metadata:  json.RawMessage(`{}`),
		Tags:      []string{"vip"},
	})
	if err != nil {
		t.Fatalf("create vip subscriber: %v", err)
	}

	vipSeg, err := f.app.queries.CreateSegment(ctx, db.CreateSegmentParams{
		ProjectID: p.id,
		Name:      "VIP Only",
		Predicate: json.RawMessage(`{"match":"all","rules":[{"field":"tags","op":"includes_any","value":["vip"]}]}`),
	})
	if err != nil {
		t.Fatalf("create vip segment: %v", err)
	}

	vipBC, err := f.app.queries.CreateBroadcast(ctx, db.CreateBroadcastParams{
		ProjectID:       p.id,
		TemplateID:      p.templateID,
		Subject:         "VIP Broadcast",
		Variables:       json.RawMessage(`{}`),
		HtmlFields:      json.RawMessage(`[]`),
		TotalRecipients: 1,
	})
	if err != nil {
		t.Fatalf("create vip broadcast: %v", err)
	}

	vipLog, err := f.app.queries.CreateEmailLog(ctx, db.CreateEmailLogParams{
		ProjectID:    p.id,
		TemplateID:   uuid.NullUUID{UUID: p.templateID, Valid: true},
		SubscriberID: uuid.NullUUID{UUID: vipSub.ID, Valid: true},
		ToEmail:      vipSub.Email,
		Subject:      "VIP Broadcast",
		Status:       "sent",
		BroadcastID:  uuid.NullUUID{UUID: vipBC.ID, Valid: true},
	})
	if err != nil {
		t.Fatalf("create vip log: %v", err)
	}
	if _, err := f.app.conn.ExecContext(ctx, `UPDATE email_logs SET opened_at = NOW(), clicked_at = NOW() WHERE id = $1`, vipLog.ID); err != nil {
		t.Fatalf("mark vip log opened/clicked: %v", err)
	}

	if _, err := f.app.conn.ExecContext(ctx, `UPDATE email_logs SET subscriber_id = $1 WHERE id = $2`, p.subscriberID, p.logID); err != nil {
		t.Fatalf("attach seeded log to non-vip subscriber: %v", err)
	}

	base := fmt.Sprintf("/api/v1/projects/%s/analytics", p.id)

	rr := f.doAsUser(f.wsA.owner, http.MethodGet, base+"/campaigns?segment_id="+vipSeg.ID.String(), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("campaigns with segment: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var campRes struct {
		Campaigns []struct {
			BroadcastID     string `json:"broadcast_id"`
			TotalRecipients int64  `json:"total_recipients"`
		} `json:"campaigns"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &campRes); err != nil {
		t.Fatalf("decode campaigns: %v", err)
	}
	if len(campRes.Campaigns) != 1 || campRes.Campaigns[0].BroadcastID != vipBC.ID.String() {
		t.Fatalf("expected only vip broadcast %s, got %+v", vipBC.ID, campRes.Campaigns)
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodGet, base+"/audience?segment_id="+vipSeg.ID.String(), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("audience with segment: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var audRes struct {
		ActiveTotal int64 `json:"active_total"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &audRes); err != nil {
		t.Fatalf("decode audience: %v", err)
	}
	if audRes.ActiveTotal != 1 {
		t.Fatalf("expected active_total=1 for VIP segment, got %d", audRes.ActiveTotal)
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodGet, base+"/engagement?segment_id="+vipSeg.ID.String(), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("engagement with segment: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var engRes struct {
		Funnel struct {
			Sent    int64 `json:"sent"`
			Opened  int64 `json:"opened"`
			Clicked int64 `json:"clicked"`
		} `json:"funnel"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &engRes); err != nil {
		t.Fatalf("decode engagement: %v", err)
	}
	if engRes.Funnel.Sent != 1 || engRes.Funnel.Opened != 1 || engRes.Funnel.Clicked != 1 {
		t.Fatalf("expected VIP engagement funnel 1/1/1, got %+v", engRes.Funnel)
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodGet, base+"/export?segment_id="+vipSeg.ID.String(), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("export with segment: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	recs, err := csv.NewReader(strings.NewReader(rr.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse export csv: %v", err)
	}
	if len(recs) != 2 || recs[1][0] != vipBC.ID.String() {
		t.Fatalf("expected 1 exported row for vip broadcast %s, got %v", vipBC.ID, recs)
	}
}

func TestNegativeValidationAudit(t *testing.T) {
	f := newIsolationFixture(t)
	p := f.wsA.p1
	zeroUUID := "00000000-0000-0000-0000-000000000000"

	rr := f.doAsUser(f.wsA.owner, http.MethodPatch, fmt.Sprintf("/api/v1/workspaces/%s", f.wsA.id), map[string]any{"name": "   "})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("rename workspace blank: expected 400, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPut, fmt.Sprintf("/api/v1/projects/%s", p.id), map[string]any{"name": "   "})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("update project blank: expected 400, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPost, fmt.Sprintf("/api/v1/projects/%s/templates", p.id), map[string]any{"name": "   "})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("create template blank: expected 400, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPost, fmt.Sprintf("/api/v1/projects/%s/keys", p.id), map[string]any{"name": "   ", "scopes": []string{"send"}})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("create api key blank: expected 400, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPost, fmt.Sprintf("/api/v1/projects/%s/subscribers", p.id), map[string]any{"email": "not-an-email"})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("create subscriber invalid email: expected 400, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPost, fmt.Sprintf("/api/v1/projects/%s/subscribers", p.id), map[string]any{"email": "ok@example.com", "status": "ghost"})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("create subscriber invalid status: expected 400, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPost, fmt.Sprintf("/api/v1/projects/%s/send", p.id), map[string]any{"to": "not-an-email", "subject": "Hi", "html_body": "<p>x</p>"})
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "valid recipient email") {
		t.Fatalf("send invalid recipient: expected 400 valid recipient email, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPatch, fmt.Sprintf("/api/v1/projects/%s/newsletters/%s", p.id, zeroUUID), map[string]any{"name": "X"})
	if rr.Code != http.StatusNotFound || strings.Contains(rr.Body.String(), "sql:") {
		t.Fatalf("patch missing newsletter: expected 404 without sql error, got %d (%s)", rr.Code, rr.Body.String())
	}

	if _, err := f.app.conn.ExecContext(context.Background(), `UPDATE campaigns SET status = 'sent' WHERE id = $1`, p.campaignID); err != nil {
		t.Fatalf("mark campaign sent: %v", err)
	}
	rr = f.doAsUser(f.wsA.owner, http.MethodPatch, fmt.Sprintf("/api/v1/projects/%s/campaigns/%s", p.id, p.campaignID), map[string]any{
		"name":         "Mutate Sent",
		"template_id":  p.templateID.String(),
		"scheduled_at": "2030-01-01T00:00:00Z",
	})
	if rr.Code != http.StatusBadRequest || strings.Contains(rr.Body.String(), "sql:") {
		t.Fatalf("patch sent campaign: expected 400 without sql error, got %d (%s)", rr.Code, rr.Body.String())
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/projects/not-a-uuid/waitlist", bytes.NewBufferString(`{"email":"ok@example.com"}`))
	req.Header.Set("Content-Type", "application/json")
	wrr := httptest.NewRecorder()
	f.app.Mux().ServeHTTP(wrr, req)
	if wrr.Code != http.StatusBadRequest {
		t.Fatalf("waitlist invalid project id: expected 400, got %d (%s)", wrr.Code, wrr.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/projects/%s/waitlist", zeroUUID), bytes.NewBufferString(`{"email":"ok@example.com"}`))
	req.Header.Set("Content-Type", "application/json")
	wrr = httptest.NewRecorder()
	f.app.Mux().ServeHTTP(wrr, req)
	if wrr.Code != http.StatusNotFound {
		t.Fatalf("waitlist missing project id: expected 404, got %d (%s)", wrr.Code, wrr.Body.String())
	}
}

func TestWorkspaceValidationJoinedAtAndMissingMember(t *testing.T) {
	f := newIsolationFixture(t)
	wsID := f.wsA.id
	zeroUUID := "00000000-0000-0000-0000-000000000000"

	rr := f.doAsUser(f.wsA.owner, http.MethodPost, fmt.Sprintf("/api/v1/workspaces/%s/users", wsID), map[string]any{
		"email":    "",
		"name":     "No Email",
		"password": "StrongPassword1!",
		"role":     "developer",
	})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("create user blank email: expected 400, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPost, fmt.Sprintf("/api/v1/workspaces/%s/users", wsID), map[string]any{
		"email":    "weak-pass-" + uuid.NewString()[:8] + "@example.com",
		"name":     "Weak Pass",
		"password": "short",
		"role":     "developer",
	})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("create user weak password: expected 400, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPost, fmt.Sprintf("/api/v1/workspaces/%s/members", wsID), map[string]any{
		"email": f.wsB.viewer.email,
		"role":  "viewer",
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("add member: expected 201, got %d (%s)", rr.Code, rr.Body.String())
	}
	var added struct {
		JoinedAt string `json:"joined_at"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&added); err != nil {
		t.Fatalf("decode add member: %v", err)
	}
	if added.JoinedAt == "" {
		t.Fatalf("expected non-empty joined_at on POST /members")
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPatch, fmt.Sprintf("/api/v1/workspaces/%s/members/%s", wsID, zeroUUID), map[string]any{
		"role": "admin",
	})
	if rr.Code != http.StatusNotFound {
		t.Fatalf("patch missing member: expected 404, got %d (%s)", rr.Code, rr.Body.String())
	}
}

func TestListCampaignsIncludesNewsletterID(t *testing.T) {
	f := newIsolationFixture(t)
	p := f.wsA.p1

	rr := f.doAsUser(f.wsA.owner, http.MethodPost, fmt.Sprintf("/api/v1/projects/%s/campaigns", p.id), map[string]any{
		"name":          "Newsletter Targeted Campaign",
		"template_id":   p.templateID.String(),
		"scheduled_at":  "2030-06-01T10:00:00Z",
		"newsletter_id": p.newsletterID.String(),
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create campaign: expected 201, got %d (%s)", rr.Code, rr.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&created); err != nil {
		t.Fatalf("decode created campaign: %v", err)
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodGet, fmt.Sprintf("/api/v1/projects/%s/campaigns", p.id), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("list campaigns: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var listed []struct {
		ID           string  `json:"id"`
		NewsletterID *string `json:"newsletter_id"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&listed); err != nil {
		t.Fatalf("decode listed campaigns: %v", err)
	}
	found := false
	for _, c := range listed {
		if c.ID == created.ID {
			found = true
			if c.NewsletterID == nil || *c.NewsletterID != p.newsletterID.String() {
				t.Fatalf("expected newsletter_id %s, got %v", p.newsletterID, c.NewsletterID)
			}
		}
	}
	if !found {
		t.Fatalf("created campaign %s not returned by GET /campaigns", created.ID)
	}
}

func TestNewsletterUpdateReturnsActiveCount(t *testing.T) {
	f := newIsolationFixture(t)
	p := f.wsA.p1

	rr := f.doAsUser(f.wsA.owner, http.MethodPut, fmt.Sprintf("/api/v1/projects/%s/subscribers/%s/newsletters", p.id, p.subscriberID), map[string]any{
		"newsletter_ids": []string{p.newsletterID.String()},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("assign subscriber to newsletter: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPatch, fmt.Sprintf("/api/v1/projects/%s/newsletters/%s", p.id, p.newsletterID), map[string]any{
		"name":        "Renamed Newsletter",
		"description": "Updated description",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("patch newsletter: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var updated struct {
		ActiveCount int64 `json:"active_count"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&updated); err != nil {
		t.Fatalf("decode patched newsletter: %v", err)
	}
	if updated.ActiveCount < 1 {
		t.Fatalf("expected active_count >= 1 after PATCH newsletter, got %d", updated.ActiveCount)
	}
}

func TestSuppressionAddAuditRecordsSource(t *testing.T) {
	f := newIsolationFixture(t)
	p := f.wsA.p1

	rr := f.doAsUser(f.wsA.owner, http.MethodPost, fmt.Sprintf("/api/v1/projects/%s/suppressions", p.id), map[string]any{
		"emails": []string{"audit-source@example.com"},
		"reason": "manual",
		"source": "legacy-esp-import",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("add suppression: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}

	var recordedSource string
	if err := f.app.conn.QueryRowContext(context.Background(), `
		SELECT COALESCE(metadata->>'source', '')
		FROM audit_log
		WHERE project_id = $1 AND action = 'suppression.add'
		ORDER BY created_at DESC
		LIMIT 1
	`, p.id).Scan(&recordedSource); err != nil {
		t.Fatalf("query suppression audit_log: %v", err)
	}
	if recordedSource != "legacy-esp-import" {
		t.Fatalf("expected audit metadata source=legacy-esp-import, got %q", recordedSource)
	}
}
