package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"github.com/senddock/senddock/internal/db"
)

func TestPasswordResetFlow(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping password reset integration test")
	}

	conn, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer conn.Close()

	queries := db.New(conn)
	authSvc := NewAuthService(queries, conn, "test-jwt-secret-at-least-32-characters")
	ctx := context.Background()

	email := "pwreset-" + uuid.NewString()[:8] + "@example.test"
	if _, err := authSvc.Register(ctx, email, "InitialPass1!", "Reset User"); err != nil {
		t.Fatalf("Register: %v", err)
	}

	user, err := queries.GetUserByEmail(ctx, email)
	if err != nil {
		t.Fatalf("GetUserByEmail: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), `DELETE FROM workspaces WHERE created_by = $1`, user.ID)
		_, _ = conn.ExecContext(context.Background(), `DELETE FROM users WHERE id = $1`, user.ID)
	})

	tok, found, err := authSvc.RequestPasswordReset(ctx, "nobody-"+uuid.NewString()[:8]+"@example.test")
	if err != nil || found || tok != "" {
		t.Fatalf("unknown email = (%q, %v, %v), want ('', false, nil)", tok, found, err)
	}

	rawToken, found, err := authSvc.RequestPasswordReset(ctx, email)
	if err != nil || !found || rawToken == "" {
		t.Fatalf("RequestPasswordReset = (%q, %v, %v)", rawToken, found, err)
	}

	if err := authSvc.ResetPasswordWithToken(ctx, rawToken, "weak"); err == nil {
		t.Fatal("expected weak password to fail validation")
	}

	if err := authSvc.ResetPasswordWithToken(ctx, rawToken, "NewStrongPass2!"); err != nil {
		t.Fatalf("ResetPasswordWithToken: %v", err)
	}

	if err := authSvc.ResetPasswordWithToken(ctx, rawToken, "AnotherPass3!"); !errors.Is(err, ErrInvalidResetToken) {
		t.Fatalf("reused token err = %v, want ErrInvalidResetToken", err)
	}

	if _, err := authSvc.Login(ctx, email, "InitialPass1!"); err == nil {
		t.Fatal("expected old password to be rejected")
	}
	if _, err := authSvc.Login(ctx, email, "NewStrongPass2!"); err != nil {
		t.Fatalf("expected login with new password to succeed: %v", err)
	}
}
