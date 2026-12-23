package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWatchtowerRequiresURLAndToken(t *testing.T) {
	if c := NewWatchtowerClient("", ""); c != nil {
		t.Fatalf("expected nil when both url and token empty")
	}
	if c := NewWatchtowerClient("http://watchtower:8080", ""); c != nil {
		t.Fatalf("expected nil when token is empty")
	}
	if c := NewWatchtowerClient("", "secret-token"); c != nil {
		t.Fatalf("expected nil when url is empty")
	}
	c := NewWatchtowerClient("http://watchtower:8080/", "secret-token")
	if c == nil || !c.Configured() {
		t.Fatalf("expected configured client when both url and token are set")
	}
}

func TestWatchtowerPingRejectsUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer valid-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	defer srv.Close()

	badClient := NewWatchtowerClient(srv.URL, "wrong-token")
	if err := badClient.Ping(context.Background()); err == nil {
		t.Fatalf("expected Ping error on 401 Unauthorized")
	}
	if badClient.Status().Healthy {
		t.Fatalf("expected Healthy=false after 401 Unauthorized")
	}

	goodClient := NewWatchtowerClient(srv.URL, "valid-token")
	if err := goodClient.Ping(context.Background()); err != nil {
		t.Fatalf("expected Ping nil on 405 with valid token, got %v", err)
	}
	if !goodClient.Status().Healthy {
		t.Fatalf("expected Healthy=true after 405 with valid token")
	}
}
