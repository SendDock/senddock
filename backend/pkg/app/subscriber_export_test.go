package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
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
}
