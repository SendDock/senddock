package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestServeSecurityTxt(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/security.txt", serveSecurityTxt)
	mux.HandleFunc("GET /security.txt", serveSecurityTxt)

	for _, path := range []string{"/.well-known/security.txt", "/security.txt"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
			t.Fatalf("%s Content-Type = %q, want text/plain", path, ct)
		}

		body := rec.Body.String()
		for _, field := range []string{
			"Contact: https://github.com/SendDock/senddock/security/advisories/new",
			"Contact: mailto:security@senddock.dev",
			"Policy: https://github.com/SendDock/senddock/blob/main/SECURITY.md",
			"Expires: ",
		} {
			if !strings.Contains(body, field) {
				t.Errorf("%s missing %q in body:\n%s", path, field, body)
			}
		}

		for _, line := range strings.Split(strings.TrimSpace(body), "\n") {
			if strings.HasPrefix(line, "Expires: ") {
				raw := strings.TrimPrefix(line, "Expires: ")
				exp, err := time.Parse(time.RFC3339, raw)
				if err != nil {
					t.Fatalf("invalid Expires timestamp %q: %v", raw, err)
				}
				if !exp.After(time.Now()) {
					t.Fatalf("security.txt Expires timestamp %v is in the past", exp)
				}
			}
		}
	}
}
