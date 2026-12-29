package webhooks

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/senddock/senddock/internal/db"
	"github.com/senddock/senddock/internal/netguard"
)

func TestServiceSendBlockedByGuard(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	allow := false
	svc := NewService(nil)
	svc.SetGuard(netguard.NewPolicy(func() bool { return allow }, nil))

	hook := db.Webhook{
		ID:        uuid.New(),
		ProjectID: uuid.New(),
		Url:       srv.URL,
		Secret:    "test-secret",
	}

	_, err := svc.send(context.Background(), hook, []byte(`{"ok":true}`))
	if err == nil {
		t.Fatal("expected loopback webhook delivery to be blocked")
	}
	if !isBlockedDestinationError(err) {
		t.Fatalf("err = %v, want blocked destination error", err)
	}

	allow = true
	status, err := svc.send(context.Background(), hook, []byte(`{"ok":true}`))
	if err != nil {
		t.Fatalf("expected delivery to succeed with override: %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
}

func TestIsBlockedDestinationError(t *testing.T) {
	for _, err := range []error{
		netguard.ErrPrivateDestination,
		netguard.ErrDisallowedPort,
		netguard.ErrEmbeddedCredentials,
	} {
		if !isBlockedDestinationError(err) {
			t.Errorf("isBlockedDestinationError(%v) = false, want true", err)
		}
	}
	if isBlockedDestinationError(errors.New("timeout")) {
		t.Error("isBlockedDestinationError(timeout) = true, want false")
	}
}
