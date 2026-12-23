package service

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/smtp"
	"net/textproto"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/senddock/senddock/internal/db"
	"github.com/senddock/senddock/internal/netguard"
)

type BounceError struct {
	Code    int
	Message string
	Stage   string
	err     error
}

func (e *BounceError) Error() string {
	return fmt.Sprintf("smtp bounce %d: %s", e.Code, e.Message)
}

func (e *BounceError) Unwrap() error {
	return e.err
}

func classifyBounce(err error) *BounceError {
	return classifyBounceStage(err, "rcpt")
}

func classifyBounceStage(err error, stage string) *BounceError {
	if err == nil {
		return nil
	}
	var protoErr *textproto.Error
	if !errors.As(err, &protoErr) {
		return nil
	}
	if protoErr.Code < 500 || protoErr.Code >= 600 {
		return nil
	}
	return &BounceError{Code: protoErr.Code, Message: protoErr.Msg, Stage: stage, err: protoErr}
}

func (s *EmailService) TestSMTP(ctx context.Context, projectID string) error {
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return errors.New("invalid project id")
	}

	project, err := s.queries.GetProjectByIDOnly(ctx, pid)
	if err != nil {
		return errors.New("project not found")
	}

	if !project.SmtpHost.Valid || !project.SmtpUser.Valid || !project.SmtpPasswordEncrypted.Valid {
		return errors.New("smtp not configured")
	}

	fromEmail := project.SmtpUser.String
	if project.FromEmail.Valid && project.FromEmail.String != "" {
		fromEmail = project.FromEmail.String
	}

	test := bodyParts{
		html: "<h2>SMTP is working!</h2><p>Your SendDock SMTP configuration is correct.</p>",
		text: "SMTP is working!\n\nYour SendDock SMTP configuration is correct.",
	}
	return s.sendSMTPWithTimeouts(project, fromEmail, "SendDock SMTP Test", test, "", smtpTestConnectTimeout, smtpTestSessionTimeout)
}

func (s *EmailService) sendSMTP(project db.Project, to, subject string, parts bodyParts, unsubscribeURL string) error {
	return s.sendSMTPWithTimeouts(project, to, subject, parts, unsubscribeURL, smtpConnectTimeout, smtpSessionTimeout)
}

func (s *EmailService) sendSMTPWithTimeouts(project db.Project, to, subject string, parts bodyParts, unsubscribeURL string, connectTimeout, sessionTimeout time.Duration) error {
	host := project.SmtpHost.String
	port := project.SmtpPort.Int32
	user := project.SmtpUser.String

	pass := project.SmtpPasswordEncrypted.String
	if s.keyring != nil {
		if decrypted, needsReencrypt, err := s.keyring.DecryptWithStatus(pass); err == nil {
			pass = decrypted
			if needsReencrypt && s.conn != nil {
				if sealed, encErr := s.keyring.Encrypt(decrypted); encErr == nil {
					if _, updErr := s.conn.ExecContext(context.Background(), `UPDATE projects SET smtp_password_encrypted = $1 WHERE id = $2`, sealed, project.ID); updErr != nil {
						slog.Warn("smtp: lazy password re-encryption failed", "project_id", project.ID, "error", updErr)
					}
				}
			}
		}
	} else if decrypted, err := Decrypt(pass, s.encSecret); err == nil {
		pass = decrypted
	}

	fromEmail := user
	if project.FromEmail.Valid && project.FromEmail.String != "" {
		fromEmail = project.FromEmail.String
	}

	from := fromEmail
	if project.FromName.Valid && project.FromName.String != "" {
		from = fmt.Sprintf("%s <%s>", project.FromName.String, fromEmail)
	}

	parts.html = inlineCSS(parts.html)
	msg := buildMIME(from, to, subject, unsubscribeURL, parts)

	addr := fmt.Sprintf("%s:%d", host, port)
	if s.deliverFn != nil {
		return s.deliverFn(host, addr, user, pass, fromEmail, to, msg, port == 465, connectTimeout, sessionTimeout, project.SmtpAllowInsecureTls)
	}
	return deliverSMTP(context.Background(), s.guard, project.ID, host, addr, user, pass, fromEmail, to, msg, port == 465, connectTimeout, sessionTimeout, project.SmtpAllowInsecureTls)
}

func smtpTLSConfig(host string, allowInsecureTLS bool) *tls.Config {
	config := &tls.Config{ServerName: host}
	if allowInsecureTLS {
		config.InsecureSkipVerify = true
	}
	return config
}

func isCertificateError(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "x509:") || strings.Contains(msg, "failed to verify certificate")
}

func certificateError(host string, allowInsecureTLS bool, err error) error {
	if allowInsecureTLS {
		return fmt.Errorf("TLS handshake with %s failed: %w", host, err)
	}
	return fmt.Errorf("TLS certificate verification failed for %s: %w. Renew the certificate, or enable \"Allow insecure TLS\" for this project under Project -> SMTP if the relay uses a self-signed or expired one", host, err)
}

const (
	smtpConnectTimeout = 10 * time.Second
	smtpSessionTimeout = 30 * time.Second

	smtpTestConnectTimeout = 5 * time.Second
	smtpTestSessionTimeout = 10 * time.Second
)

func wrapDialError(addr string, connectTimeout time.Duration, err error) error {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Errorf("could not reach SMTP server at %s within %s. The host or port may be wrong, or your network is blocking outbound SMTP (residential ISPs often block ports 25/465/587). Try from a cloud server or use a local SMTP catcher like Mailpit", addr, connectTimeout)
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		if strings.Contains(err.Error(), "connection refused") {
			return fmt.Errorf("connection to %s refused. The SMTP server is up but not accepting connections on this port — confirm the port number with your provider", addr)
		}
		if strings.Contains(err.Error(), "no such host") {
			return fmt.Errorf("DNS lookup failed for SMTP host. Confirm the hostname is correct (no typos, no http:// prefix)")
		}
	}
	return fmt.Errorf("smtp connection failed: %w", err)
}

func deliverSMTP(ctx context.Context, guard *netguard.Policy, projectID uuid.UUID, host, addr, user, pass, from, to string, msg []byte, implicitTLS bool, connectTimeout, sessionTimeout time.Duration, allowInsecureTLS bool) error {
	tlsConfig := smtpTLSConfig(host, allowInsecureTLS)

	var conn net.Conn
	var err error
	if guard != nil {
		rawConn, dialErr := guard.DialContext(ctx, "tcp", addr, connectTimeout)
		if dialErr != nil {
			if errors.Is(dialErr, netguard.ErrPrivateDestination) || errors.Is(dialErr, netguard.ErrInvalidDestination) {
				slog.Warn("smtp: delivery blocked", "project_id", projectID, "host", host, "error", dialErr)
				return dialErr
			}
			return wrapDialError(addr, connectTimeout, dialErr)
		}
		if implicitTLS {
			tlsConn := tls.Client(rawConn, tlsConfig)
			handshakeCtx, cancel := context.WithTimeout(ctx, connectTimeout)
			err = tlsConn.HandshakeContext(handshakeCtx)
			cancel()
			if err != nil {
				rawConn.Close()
				if isCertificateError(err) {
					return certificateError(host, allowInsecureTLS, err)
				}
				return wrapDialError(addr, connectTimeout, err)
			}
			conn = tlsConn
		} else {
			conn = rawConn
		}
	} else {
		dialer := &net.Dialer{Timeout: connectTimeout}
		if implicitTLS {
			conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsConfig)
		} else {
			conn, err = dialer.Dial("tcp", addr)
		}
		if err != nil {
			if isCertificateError(err) {
				return certificateError(host, allowInsecureTLS, err)
			}
			return wrapDialError(addr, connectTimeout, err)
		}
	}
	defer conn.Close()

	if err := conn.SetDeadline(time.Now().Add(sessionTimeout)); err != nil {
		return fmt.Errorf("smtp set deadline failed: %w", err)
	}

	return deliverSMTPConn(conn, host, user, pass, from, to, msg, implicitTLS, allowInsecureTLS)
}

func deliverSMTPConn(conn net.Conn, host, user, pass, from, to string, msg []byte, implicitTLS, allowInsecureTLS bool) error {
	tlsConfig := smtpTLSConfig(host, allowInsecureTLS)
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return fmt.Errorf("smtp client failed: %w", err)
	}
	defer client.Close()

	if !implicitTLS {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err = client.StartTLS(tlsConfig); err != nil {
				if isCertificateError(err) {
					return certificateError(host, allowInsecureTLS, err)
				}
				return fmt.Errorf("smtp starttls failed: %w", err)
			}
		}
	}

	if user != "" || pass != "" {
		auth := smtp.PlainAuth("", user, pass, host)
		if err = client.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth failed: %w", err)
		}
	}

	if err = client.Mail(from); err != nil {
		if be := classifyBounceStage(err, "mail"); be != nil {
			return be
		}
		return fmt.Errorf("smtp mail from failed: %w", err)
	}

	if err = client.Rcpt(to); err != nil {
		if be := classifyBounceStage(err, "rcpt"); be != nil {
			return be
		}
		return fmt.Errorf("smtp rcpt to failed: %w", err)
	}

	w, err := client.Data()
	if err != nil {
		if be := classifyBounceStage(err, "data"); be != nil {
			return be
		}
		return fmt.Errorf("smtp data failed: %w", err)
	}
	if _, err = w.Write(msg); err != nil {
		if be := classifyBounceStage(err, "data"); be != nil {
			return be
		}
		return fmt.Errorf("smtp write failed: %w", err)
	}
	if err = w.Close(); err != nil {
		if be := classifyBounceStage(err, "data"); be != nil {
			return be
		}
		return fmt.Errorf("smtp close failed: %w", err)
	}

	return client.Quit()
}
