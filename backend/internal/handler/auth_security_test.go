package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/senddock/senddock/internal/service"
	"github.com/senddock/senddock/pkg/auth"
)

func TestAPIKeyCapabilityAllowlist(t *testing.T) {
	mapped := []service.Capability{
		service.CapSendTransactional,
		service.CapBroadcast,
		service.CapSubscribersWrite,
		service.CapTemplatesWrite,
		service.CapWebhooksWrite,
		service.CapCampaignsWrite,
		service.CapSuppressionsWrite,
	}
	for _, c := range mapped {
		if capabilityToScope[c] == "" {
			t.Errorf("expected capability %q to map to an API key scope", c)
		}
	}
	denied := []service.Capability{
		service.CapMembersManage,
		service.CapWorkspaceDelete,
		service.CapProjectSettings,
		service.CapAPIKeysManage,
	}
	for _, c := range denied {
		if capabilityToScope[c] != "" {
			t.Errorf("API keys must NOT be allowed capability %q", c)
		}
	}
}

func TestRequireCapAndReadScopeForAPIKeys(t *testing.T) {
	reqWithScopes := func(scopes []string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/projects/p1/send", nil)
		ctx := context.WithValue(r.Context(), auth.ProjectIDKey, "p1")
		ctx = context.WithValue(ctx, auth.APIKeyScopesKey, scopes)
		return r.WithContext(ctx)
	}

	rr := httptest.NewRecorder()
	pid, _, ok := requireCap(rr, reqWithScopes([]string{service.ScopeSend}), nil, service.CapSendTransactional)
	if !ok || pid != "p1" {
		t.Fatalf("expected send scope to allow CapSendTransactional, ok=%v pid=%q", ok, pid)
	}

	rr = httptest.NewRecorder()
	if _, _, ok := requireCap(rr, reqWithScopes([]string{service.ScopeSend}), nil, service.CapBroadcast); ok {
		t.Fatal("expected missing broadcast scope to be denied")
	}
	if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "this key lacks the broadcast scope") {
		t.Fatalf("got %d %s, want 403 lacks the broadcast scope", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	if _, ok := requireReadScope(rr, reqWithScopes([]string{service.ScopeSend}), nil, service.ScopeStatsRead); ok {
		t.Fatal("expected missing stats:read scope to be denied")
	}
	if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "this key lacks the stats:read scope") {
		t.Fatalf("got %d %s, want 403 lacks the stats:read scope", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	if pid, ok := requireReadScope(rr, reqWithScopes([]string{service.ScopeTemplatesRead}), nil, service.ScopeTemplatesRead); !ok || pid != "p1" {
		t.Fatalf("expected templates:read scope to pass, ok=%v pid=%q", ok, pid)
	}
}

func TestLockoutKeyDeterministicAndCaseInsensitive(t *testing.T) {
	a := lockoutKey("login_fail:", "User@Example.com")
	b := lockoutKey("login_fail:", "  user@example.com ")
	if a != b {
		t.Fatalf("lockout key should be case/space-insensitive: %q vs %q", a, b)
	}
	if lockoutKey("login_fail:", "a@b.com") == lockoutKey("2fa_fail:", "a@b.com") {
		t.Fatal("different prefixes must produce different keys")
	}
}

type fakeLimiter struct {
	counts map[string]int64
}

func (f *fakeLimiter) Count(_ context.Context, key string) int64 { return f.counts[key] }
func (f *fakeLimiter) Increment(_ context.Context, key string, _ time.Duration) (int64, error) {
	f.counts[key]++
	return f.counts[key], nil
}
func (f *fakeLimiter) Delete(_ context.Context, keys ...string) {
	for _, k := range keys {
		delete(f.counts, k)
	}
}

func TestLockoutThreshold(t *testing.T) {
	h := &AuthHandler{limiter: &fakeLimiter{counts: map[string]int64{}}}
	ctx := context.Background()
	key := lockoutKey("login_fail:", "brute@example.com")

	for i := 0; i < maxLoginAttempts; i++ {
		if h.locked(ctx, key, maxLoginAttempts) {
			t.Fatalf("locked too early at attempt %d", i)
		}
		h.recordFailure(ctx, key)
	}
	if !h.locked(ctx, key, maxLoginAttempts) {
		t.Fatal("should be locked after reaching the attempt limit")
	}
	h.clearFailures(ctx, key)
	if h.locked(ctx, key, maxLoginAttempts) {
		t.Fatal("clearing failures should unlock the account")
	}
}

func TestLockoutNoopWithoutLimiter(t *testing.T) {
	h := &AuthHandler{} // no limiter configured
	ctx := context.Background()
	if h.locked(ctx, "k", 1) {
		t.Fatal("must never lock when no limiter is configured")
	}
	h.recordFailure(ctx, "k") // must not panic
	h.clearFailures(ctx, "k")
}
