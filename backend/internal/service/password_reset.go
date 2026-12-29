package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/senddock/senddock/internal/db"
	"golang.org/x/crypto/bcrypt"
)

const passwordResetTokenTTL = 30 * time.Minute

var ErrInvalidResetToken = errors.New("invalid or expired password reset link")

type PasswordResetMailer interface {
	SendPasswordReset(ctx context.Context, toEmail, resetURL string) error
}

type SystemSMTPConfig struct {
	Host     string
	Port     int
	User     string
	Password string
	From     string
}

type SystemSMTPMailer struct {
	cfg SystemSMTPConfig
}

func NewSystemSMTPMailer(cfg SystemSMTPConfig) *SystemSMTPMailer {
	if strings.TrimSpace(cfg.Host) == "" || strings.TrimSpace(cfg.From) == "" {
		return nil
	}
	if cfg.Port <= 0 {
		cfg.Port = 587
	}
	return &SystemSMTPMailer{cfg: cfg}
}

func (m *SystemSMTPMailer) SendPasswordReset(ctx context.Context, toEmail, resetURL string) error {
	subject := "Reset your SendDock password"
	parts := bodyParts{
		html: fmt.Sprintf(`<p>We received a request to reset your SendDock password.</p><p><a href="%s">Reset your password</a></p><p>This link expires in 30 minutes. If you did not request this, you can safely ignore this email.</p>`, resetURL),
		text: fmt.Sprintf("We received a request to reset your SendDock password.\n\nReset your password: %s\n\nThis link expires in 30 minutes. If you did not request this, you can safely ignore this email.", resetURL),
	}
	msg := buildMIME(m.cfg.From, toEmail, subject, "", parts)
	addr := fmt.Sprintf("%s:%d", m.cfg.Host, m.cfg.Port)
	return deliverSMTP(ctx, nil, uuid.Nil, m.cfg.Host, addr, m.cfg.User, m.cfg.Password, m.cfg.From, toEmail, msg, m.cfg.Port == 465, smtpConnectTimeout, smtpSessionTimeout, false)
}

func (s *AuthService) RequestPasswordReset(ctx context.Context, email string) (string, bool, error) {
	addr := strings.ToLower(strings.TrimSpace(email))
	if addr == "" || !strings.Contains(addr, "@") {
		return "", false, nil
	}

	user, err := s.queries.GetUserByEmail(ctx, addr)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		return "", false, err
	}

	rawToken, err := generateRandomToken()
	if err != nil {
		return "", false, err
	}
	tokenHash := hashToken(rawToken)
	expiresAt := time.Now().Add(passwordResetTokenTTL)

	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM password_reset_tokens WHERE user_id = $1 AND used_at IS NULL`, user.ID); err != nil {
		return "", false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO password_reset_tokens (user_id, token_hash, expires_at) VALUES ($1, $2, $3)`, user.ID, tokenHash, expiresAt); err != nil {
		return "", false, err
	}
	if err := tx.Commit(); err != nil {
		return "", false, err
	}

	return rawToken, true, nil
}

func (s *AuthService) ResetPasswordWithToken(ctx context.Context, rawToken, newPassword string) error {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return ErrInvalidResetToken
	}
	if err := ValidatePassword(newPassword); err != nil {
		return err
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}

	tokenHash := hashToken(rawToken)

	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var tokenID, userID uuid.UUID
	err = tx.QueryRowContext(ctx, `
		SELECT id, user_id
		FROM password_reset_tokens
		WHERE token_hash = $1 AND used_at IS NULL AND expires_at > NOW()
		FOR UPDATE
	`, tokenHash).Scan(&tokenID, &userID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInvalidResetToken
		}
		return err
	}

	if _, err := tx.ExecContext(ctx, `UPDATE password_reset_tokens SET used_at = NOW() WHERE id = $1`, tokenID); err != nil {
		return err
	}

	q := db.New(tx)
	if err := q.UpdateUserPassword(ctx, db.UpdateUserPasswordParams{
		ID:           userID,
		PasswordHash: sql.NullString{String: string(hash), Valid: true},
	}); err != nil {
		return err
	}
	if err := q.DeleteUserRefreshTokens(ctx, userID); err != nil {
		return err
	}

	return tx.Commit()
}
