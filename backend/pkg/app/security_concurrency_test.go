package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/senddock/senddock/internal/db"
	"github.com/senddock/senddock/internal/middleware"
	"github.com/senddock/senddock/internal/service"
)

func TestCSVFormulaInjectionEscaped(t *testing.T) {
	f := newIsolationFixture(t)
	ctx := context.Background()
	p := f.wsA.p1

	formulaSubject := `=HYPERLINK("http://evil.test","click")`
	bc, err := f.app.queries.CreateBroadcast(ctx, db.CreateBroadcastParams{
		ProjectID:       p.id,
		TemplateID:      p.templateID,
		Subject:         formulaSubject,
		Variables:       json.RawMessage(`{}`),
		HtmlFields:      json.RawMessage(`[]`),
		TotalRecipients: 1,
	})
	if err != nil {
		t.Fatalf("CreateBroadcast: %v", err)
	}

	if _, err := f.app.queries.CreateEmailLog(ctx, db.CreateEmailLogParams{
		ProjectID:   p.id,
		TemplateID:  uuid.NullUUID{UUID: p.templateID, Valid: true},
		ToEmail:     "safe@isolation.test",
		Subject:     `+CMD|'/C calc'!A0`,
		Status:      "failed",
		Error:       sql.NullString{String: "-1+1", Valid: true},
		BroadcastID: uuid.NullUUID{UUID: bc.ID, Valid: true},
	}); err != nil {
		t.Fatalf("CreateEmailLog: %v", err)
	}

	rr := f.doAsUser(f.wsA.owner, http.MethodGet, fmt.Sprintf("/api/v1/projects/%s/analytics/export", p.id), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("analytics export: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	recs, err := csv.NewReader(strings.NewReader(rr.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse analytics csv: %v", err)
	}
	foundBC := false
	for _, row := range recs[1:] {
		if row[0] == bc.ID.String() {
			foundBC = true
			if row[1] != "'"+formulaSubject {
				t.Fatalf("expected escaped formula subject %q, got %q", "'"+formulaSubject, row[1])
			}
		}
	}
	if !foundBC {
		t.Fatalf("broadcast %s not found in analytics export", bc.ID)
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodGet, fmt.Sprintf("/api/v1/projects/%s/logs/export.csv", p.id), nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("logs export: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	logRecs, err := csv.NewReader(strings.NewReader(rr.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse logs csv: %v", err)
	}
	foundLog := false
	for _, row := range logRecs[1:] {
		if row[1] == "safe@isolation.test" {
			foundLog = true
			if row[2] != `'+CMD|'/C calc'!A0` {
				t.Fatalf("expected escaped log subject, got %q", row[2])
			}
			if row[4] != `'-1+1` {
				t.Fatalf("expected escaped log error, got %q", row[4])
			}
		}
	}
	if !foundLog {
		t.Fatalf("formula log row not found in logs export")
	}
}

func TestBatchSendRejectsInvalidEmails(t *testing.T) {
	f := newIsolationFixture(t)
	ctx := context.Background()
	p := f.wsA.p1

	suppressedEmail := "suppressed-batch@isolation.test"
	if _, err := f.app.suppressions.Add(ctx, p.id, suppressedEmail, service.SuppressionReasonManual, "test"); err != nil {
		t.Fatalf("Add suppression: %v", err)
	}

	rr := f.doAsUser(f.wsA.owner, http.MethodPut, fmt.Sprintf("/api/v1/projects/%s/smtp", p.id), map[string]any{
		"smtp_host":     "93.184.216.34",
		"smtp_port":     587,
		"smtp_user":     "mailer@isolation.test",
		"smtp_password": "secret-password",
		"from_email":    "mailer@isolation.test",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("configure smtp: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}

	rr = f.doAsUser(f.wsA.owner, http.MethodPost, fmt.Sprintf("/api/v1/projects/%s/send/batch", p.id), map[string]any{
		"template_id": p.templateID.String(),
		"recipients": []map[string]any{
			{"to": ""},
			{"to": "not-an-email"},
			{"to": suppressedEmail},
		},
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("batch send: expected 200, got %d (%s)", rr.Code, rr.Body.String())
	}
	var res struct {
		Sent       int `json:"sent"`
		Failed     int `json:"failed"`
		Suppressed int `json:"suppressed"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode batch response: %v", err)
	}
	if res.Sent != 0 || res.Failed != 2 || res.Suppressed != 1 {
		t.Fatalf("expected sent=0 failed=2 suppressed=1, got %+v", res)
	}

	var badLogCount int
	if err := f.app.conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM email_logs WHERE project_id = $1 AND to_email = 'not-an-email'`, p.id).Scan(&badLogCount); err != nil {
		t.Fatalf("count bad logs: %v", err)
	}
	if badLogCount != 0 {
		t.Fatalf("expected 0 email_logs for invalid email, got %d", badLogCount)
	}
}

func TestConcurrentPasswordResetSingleUse(t *testing.T) {
	f := newIsolationFixture(t)
	ctx := context.Background()

	authSvc := service.NewAuthService(f.app.queries, f.app.conn, f.secret)
	token, issued, err := authSvc.RequestPasswordReset(ctx, f.wsA.developer.email)
	if err != nil || !issued || token == "" {
		t.Fatalf("RequestPasswordReset: issued=%v err=%v", issued, err)
	}

	const workers = 8
	codes := make([]int, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			body, _ := json.Marshal(map[string]string{
				"token":        token,
				"new_password": fmt.Sprintf("StrongPass%d!2026", idx),
			})
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/reset-password", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			rr := httptest.NewRecorder()
			f.app.Mux().ServeHTTP(rr, req)
			codes[idx] = rr.Code
		}(i)
	}
	close(start)
	wg.Wait()

	okCount := 0
	badCount := 0
	for _, c := range codes {
		switch c {
		case http.StatusOK:
			okCount++
		case http.StatusBadRequest:
			badCount++
		default:
			t.Fatalf("unexpected status %d in concurrent reset (%v)", c, codes)
		}
	}
	if okCount != 1 || badCount != workers-1 {
		t.Fatalf("expected exactly 1 success and %d rejections, got ok=%d bad=%d (%v)", workers-1, okCount, badCount, codes)
	}
}

func TestConcurrentSubscriberCreateUnique(t *testing.T) {
	f := newIsolationFixture(t)
	p := f.wsA.p1
	email := fmt.Sprintf("race-%s@isolation.test", uuid.NewString()[:8])

	const workers = 8
	codes := make([]int, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			rr := f.doAsUser(f.wsA.owner, http.MethodPost, fmt.Sprintf("/api/v1/projects/%s/subscribers", p.id), map[string]any{
				"email": email,
				"name":  "Race User",
			})
			codes[idx] = rr.Code
		}(i)
	}
	close(start)
	wg.Wait()

	created := 0
	conflicts := 0
	for _, c := range codes {
		switch c {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
			conflicts++
		default:
			t.Fatalf("unexpected status %d in concurrent subscriber create (%v)", c, codes)
		}
	}
	if created != 1 || conflicts != workers-1 {
		t.Fatalf("expected 1 created and %d conflicts, got created=%d conflicts=%d (%v)", workers-1, created, conflicts, codes)
	}
}

func TestBodySizeLimitRejectsOversizedPayload(t *testing.T) {
	f := newIsolationFixture(t)
	p := f.wsA.p1

	oversized := `{"name":"` + strings.Repeat("a", 11*1024*1024) + `"}`
	req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/projects/%s/templates", p.id), strings.NewReader(oversized))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "access_token", Value: f.wsA.owner.token})
	rr := httptest.NewRecorder()
	middleware.LimitBody(f.app.Mux()).ServeHTTP(rr, req)

	if rr.Code != http.StatusBadRequest && rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 400 or 413 for oversized body, got %d (%s)", rr.Code, rr.Body.String())
	}
}
