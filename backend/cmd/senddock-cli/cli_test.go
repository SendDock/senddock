package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/senddock/senddock/internal/service"
)

func newTestEnv(stdin string, envMap map[string]string) (*cliEnv, *bytes.Buffer, *bytes.Buffer) {
	var stdout, stderr bytes.Buffer
	env := &cliEnv{
		stdin:  strings.NewReader(stdin),
		stdout: &stdout,
		stderr: &stderr,
		getenv: func(k string) string { return envMap[k] },
	}
	return env, &stdout, &stderr
}

func TestCLIHelpAndVersion(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"--help"},
		{"admin", "--help"},
		{"secrets", "--help"},
		{"license", "--help"},
		{"migrate", "--help"},
		{"health", "--help"},
		{"version", "--help"},
	} {
		env, stdout, _ := newTestEnv("", nil)
		if code := env.run(args); code != exitOK {
			t.Errorf("run(%v) = %d, want %d", args, code, exitOK)
		}
		if stdout.Len() == 0 && len(args) > 0 && args[0] != "health" && args[0] != "version" {
			t.Errorf("run(%v) wrote empty stdout", args)
		}
	}

	env, _, _ := newTestEnv("", nil)
	if code := env.run([]string{"nonexistent"}); code != exitUsage {
		t.Fatalf("unknown command = %d, want %d", code, exitUsage)
	}

	env, stdout, _ := newTestEnv("", nil)
	if code := env.run([]string{"version", "--json"}); code != exitOK {
		t.Fatalf("version --json = %d, want %d", code, exitOK)
	}
	var v map[string]string
	if err := json.Unmarshal(stdout.Bytes(), &v); err != nil || v["version"] == "" {
		t.Fatalf("invalid version json: %q err=%v", stdout.String(), err)
	}
}

func TestCLIHealthMissingDB(t *testing.T) {
	env, stdout, _ := newTestEnv("", map[string]string{})
	if code := env.run([]string{"health", "--json"}); code != exitSystem {
		t.Fatalf("health without DATABASE_URL = %d, want %d", code, exitSystem)
	}
	if !strings.Contains(stdout.String(), `"unhealthy"`) {
		t.Fatalf("expected unhealthy status, got %s", stdout.String())
	}
}

func TestCLIAdminLifecycleAndSecretsRotate(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping CLI database integration tests")
	}

	email := "cli-test-" + uuid.NewString()[:8] + "@example.test"
	envMap := map[string]string{
		"DATABASE_URL": dsn,
		"JWT_SECRET":   "cli-test-jwt-secret-that-is-at-least-32-chars",
	}

	env, stdout, stderr := newTestEnv("InitialPass123!\n", envMap)
	if code := env.run([]string{"admin", "create", "--email", email, "--name", "CLI Admin", "--json"}); code != exitOK {
		t.Fatalf("admin create = %d, stderr=%s", code, stderr.String())
	}

	var created struct {
		UserID      string `json:"user_id"`
		WorkspaceID string `json:"workspace_id"`
		Email       string `json:"email"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &created); err != nil {
		t.Fatalf("parse create json: %v (%s)", err, stdout.String())
	}
	if created.UserID == "" || created.WorkspaceID == "" || created.Email != email {
		t.Fatalf("unexpected create output: %+v", created)
	}

	t.Cleanup(func() {
		conn, err := env.openDB()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.ExecContext(context.Background(), `DELETE FROM workspaces WHERE id = $1`, created.WorkspaceID)
		_, _ = conn.ExecContext(context.Background(), `DELETE FROM users WHERE id = $1`, created.UserID)
	})

	envList, listOut, listErr := newTestEnv("", envMap)
	if code := envList.run([]string{"admin", "list", "--json"}); code != exitOK {
		t.Fatalf("admin list = %d, stderr=%s", code, listErr.String())
	}
	if !strings.Contains(listOut.String(), email) {
		t.Fatalf("admin list did not include %s: %s", email, listOut.String())
	}

	envReset, _, resetErr := newTestEnv("RotatedPass456!\n", envMap)
	if code := envReset.run([]string{"admin", "reset-password", "--email", email, "--yes", "--json"}); code != exitOK {
		t.Fatalf("admin reset-password = %d, stderr=%s", code, resetErr.String())
	}

	envHealth, healthOut, _ := newTestEnv("", envMap)
	if code := envHealth.run([]string{"health", "--json"}); code != exitOK {
		t.Fatalf("health = %d, stdout=%s", code, healthOut.String())
	}
	if !strings.Contains(healthOut.String(), `"postgres": "ok"`) {
		t.Fatalf("expected postgres ok, got %s", healthOut.String())
	}

	oldKey := "old-cli-rotation-key-at-least-32-chars-001"
	newKey := "new-cli-rotation-key-at-least-32-chars-002"
	legacyCT, err := service.Encrypt("smtp-secret-value", oldKey)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}

	conn, err := env.openDB()
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer conn.Close()

	var projID string
	err = conn.QueryRowContext(context.Background(), `
		INSERT INTO projects (user_id, workspace_id, name, smtp_password_encrypted)
		VALUES ($1, $2, 'CLI Rotate Project', $3)
		RETURNING id::text
	`, created.UserID, created.WorkspaceID, legacyCT).Scan(&projID)
	if err != nil {
		t.Fatalf("insert test project: %v", err)
	}

	rotEnv := map[string]string{
		"DATABASE_URL":    dsn,
		"ENCRYPTION_KEYS": newKey + "," + oldKey,
	}
	envDry, dryOut, dryErr := newTestEnv("", rotEnv)
	_ = envDry.run([]string{"secrets", "rotate", "--dry-run", "--json"})
	if dryOut.Len() == 0 {
		t.Fatalf("expected json output from secrets rotate --dry-run, stderr=%s", dryErr.String())
	}
	var drySum rotateSummary
	if err := json.Unmarshal(dryOut.Bytes(), &drySum); err != nil {
		t.Fatalf("parse dry-run summary: %v (%s)", err, dryOut.String())
	}
	if !drySum.DryRun || drySum.Rotated < 1 {
		t.Fatalf("expected dry-run rotated >= 1, got %+v", drySum)
	}
}
