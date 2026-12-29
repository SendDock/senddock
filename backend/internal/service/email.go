package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/senddock/senddock/internal/cache"
	"github.com/senddock/senddock/internal/db"
	"github.com/senddock/senddock/internal/metrics"
	"github.com/senddock/senddock/internal/netguard"
	"github.com/senddock/senddock/internal/webhooks"
)

type WebhookDispatcher interface {
	Enqueue(ctx context.Context, event webhooks.Event)
}

type PublicURLProvider interface {
	PublicURL() string
}

type EmailService struct {
	queries        *db.Queries
	conn           *sql.DB
	settings       PublicURLProvider
	encSecret      string
	prevSignSecret string
	keyring        *Keyring
	cache          *cache.Redis
	hooks          WebhookDispatcher
	suppressions   *SuppressionService
	segments       *SegmentService
	guard          *netguard.Policy
	deliverFn      func(host, addr, user, pass, from, to string, msg []byte, implicitTLS bool, connectTimeout, sessionTimeout time.Duration, allowInsecureTLS bool) error
}

func (s *EmailService) SetSegmentService(seg *SegmentService) {
	s.segments = seg
}

func (s *EmailService) SetGuard(guard *netguard.Policy) {
	s.guard = guard
}

func (s *EmailService) SetKeyring(kr *Keyring, conn *sql.DB) {
	s.keyring = kr
	s.conn = conn
}

func (s *EmailService) SetPreviousSignSecret(secret string) {
	s.prevSignSecret = secret
}

func NewEmailService(queries *db.Queries, settings PublicURLProvider, encSecret string, redis *cache.Redis, hooks WebhookDispatcher, suppressions *SuppressionService) *EmailService {
	return &EmailService{queries: queries, settings: settings, encSecret: encSecret, cache: redis, hooks: hooks, suppressions: suppressions}
}

func (s *EmailService) publicURL() string {
	return s.settings.PublicURL()
}

type SendResult struct {
	Sent        int        `json:"sent"`
	Failed      int        `json:"failed"`
	Suppressed  int        `json:"suppressed,omitempty"`
	BroadcastID *uuid.UUID `json:"broadcast_id,omitempty"`
}

var (
	ErrRecipientSuppressed = errors.New("recipient is on the project suppression list")
	ErrNotEmailTemplate    = errors.New("only email templates can be sent; page templates are for hosted pages")
)

func requireEmailTemplate(template db.Template) error {
	if template.Type != "email" {
		return ErrNotEmailTemplate
	}
	return nil
}

func (s *EmailService) logSuppressed(ctx context.Context, projectID uuid.UUID, subscriberID, templateID uuid.NullUUID, newsletterID uuid.NullUUID, to, subject string, broadcastID uuid.NullUUID) {
	_, _ = s.queries.CreateEmailLog(ctx, db.CreateEmailLogParams{
		ProjectID:    projectID,
		SubscriberID: subscriberID,
		TemplateID:   templateID,
		ToEmail:      to,
		Subject:      subject,
		Status:       "suppressed",
		Error:        sql.NullString{String: "recipient on suppression list", Valid: true},
		BroadcastID:  broadcastID,
		NewsletterID: newsletterID,
	})
}

func (s *EmailService) SendToSubscriber(ctx context.Context, projectID, subscriberID, templateID string) (SendResult, error) {
	if err := requireAuthorizedProject(ctx, projectID); err != nil {
		return SendResult{}, err
	}
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return SendResult{}, errors.New("invalid project id")
	}

	project, err := s.queries.GetProjectByIDOnly(ctx, pid)
	if err != nil {
		return SendResult{}, errors.New("project not found")
	}

	if !project.SmtpHost.Valid || !project.SmtpUser.Valid || !project.SmtpPasswordEncrypted.Valid {
		return SendResult{}, errors.New("smtp not configured")
	}

	tid, err := uuid.Parse(templateID)
	if err != nil {
		return SendResult{}, errors.New("invalid template id")
	}

	template, err := s.queries.GetTemplateByID(ctx, db.GetTemplateByIDParams{ID: tid, ProjectID: pid})
	if err != nil {
		return SendResult{}, errors.New("template not found")
	}
	if err := requireEmailTemplate(template); err != nil {
		return SendResult{}, err
	}

	sid, err := uuid.Parse(subscriberID)
	if err != nil {
		return SendResult{}, errors.New("invalid subscriber id")
	}

	sub, err := s.queries.GetSubscriberByID(ctx, db.GetSubscriberByIDParams{ID: sid, ProjectID: pid})
	if err != nil {
		return SendResult{}, errors.New("subscriber not found")
	}

	if sub.Status != "active" {
		return SendResult{}, errors.New("subscriber is not active")
	}

	if s.suppressions != nil && s.suppressions.IsSuppressed(ctx, pid, sub.Email) {
		s.logSuppressed(ctx, pid, uuid.NullUUID{UUID: sid, Valid: true}, uuid.NullUUID{UUID: tid, Valid: true}, uuid.NullUUID{}, sub.Email, template.Subject, uuid.NullUUID{})
		return SendResult{Suppressed: 1}, nil
	}

	parts := ensureUnsubscribeFooter(bodyParts{html: template.HtmlBody, text: template.TextBody})
	parts.html = replaceCustomVariables(parts.html, sub, true)
	parts.text = replaceCustomVariables(parts.text, sub, false)
	parts.html = replaceVariables(parts.html, sub)
	parts.text = replaceVariablesSimple(parts.text, sub)
	subject := replaceCustomVariables(template.Subject, sub, false)
	subject = replaceVariablesSimple(subject, sub)

	unsubURL := s.unsubURL(pid.String(), sid.String())
	parts.html = strings.ReplaceAll(parts.html, "{{unsubscribe_url}}", unsubURL)
	parts.text = strings.ReplaceAll(parts.text, "{{unsubscribe_url}}", unsubURL)

	sendErr := s.trackAndSend(ctx, project, pid, uuid.NullUUID{UUID: sid, Valid: true}, uuid.NullUUID{UUID: tid, Valid: true}, sub.Email, subject, parts, unsubURL, uuid.NullUUID{}, uuid.NullUUID{})
	if sendErr != nil {
		return SendResult{Failed: 1}, sendErr
	}
	return SendResult{Sent: 1}, nil
}

func (s *EmailService) Broadcast(ctx context.Context, projectID, templateID, subjectOverride string, campaignVars json.RawMessage, htmlFields []string, segmentID, newsletterID string) (SendResult, error) {
	if err := requireAuthorizedProject(ctx, projectID); err != nil {
		return SendResult{}, err
	}
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return SendResult{}, errors.New("invalid project id")
	}

	project, err := s.queries.GetProjectByIDOnly(ctx, pid)
	if err != nil {
		return SendResult{}, errors.New("project not found")
	}

	if !project.SmtpHost.Valid || !project.SmtpUser.Valid || !project.SmtpPasswordEncrypted.Valid {
		return SendResult{}, errors.New("smtp not configured")
	}

	if !IsPublicURLReachable(s.publicURL()) {
		return SendResult{}, errors.New("your public URL is not set to a publicly reachable address. Broadcasts need a working unsubscribe link before they can be sent. Set it under Settings → Instance")
	}

	tid, err := uuid.Parse(templateID)
	if err != nil {
		return SendResult{}, errors.New("invalid template id")
	}

	template, err := s.queries.GetTemplateByID(ctx, db.GetTemplateByIDParams{ID: tid, ProjectID: pid})
	if err != nil {
		return SendResult{}, errors.New("template not found")
	}
	if err := requireEmailTemplate(template); err != nil {
		return SendResult{}, err
	}

	if segmentID != "" && newsletterID != "" {
		return SendResult{}, errors.New("choose either a segment or a newsletter, not both")
	}

	broadcastNewsletter := uuid.NullUUID{}
	if newsletterID != "" {
		nid, err := uuid.Parse(newsletterID)
		if err != nil {
			return SendResult{}, errors.New("invalid newsletter id")
		}
		if _, err := s.queries.GetNewsletterByID(ctx, db.GetNewsletterByIDParams{ID: nid, ProjectID: pid}); err != nil {
			return SendResult{}, errors.New("newsletter not found")
		}
		broadcastNewsletter = uuid.NullUUID{UUID: nid, Valid: true}
	}

	recipients := make([]SubscriberRef, 0)
	if newsletterID != "" {
		subscribers, err := s.queries.ListActiveNewsletterSubscribers(ctx, db.ListActiveNewsletterSubscribersParams{
			NewsletterID: broadcastNewsletter.UUID,
			ProjectID:    pid,
		})
		if err != nil {
			return SendResult{}, err
		}
		for _, sub := range subscribers {
			recipients = append(recipients, SubscriberRef{ID: sub.ID, Email: sub.Email})
		}
	} else if segmentID != "" {
		if s.segments == nil {
			return SendResult{}, errors.New("segments not available")
		}
		refs, err := s.segments.RecipientsByID(ctx, projectID, segmentID, true)
		if err != nil {
			return SendResult{}, err
		}
		recipients = refs
	} else {
		subscribers, err := s.queries.ListActiveSubscribersByProject(ctx, pid)
		if err != nil {
			return SendResult{}, err
		}
		for _, sub := range subscribers {
			recipients = append(recipients, SubscriberRef{ID: sub.ID, Email: sub.Email})
		}
	}

	if len(recipients) == 0 {
		return SendResult{}, errors.New("no active subscribers")
	}

	total := len(recipients)

	baseSubject := template.Subject
	if subjectOverride != "" {
		baseSubject = subjectOverride
	}

	variablesJSON := campaignVars
	if len(variablesJSON) == 0 {
		variablesJSON = []byte("{}")
	}

	htmlFieldsJSON := []byte("[]")
	if len(htmlFields) > 0 {
		if b, err := json.Marshal(htmlFields); err == nil {
			htmlFieldsJSON = b
		}
	}

	broadcast, err := s.queries.CreateBroadcast(ctx, db.CreateBroadcastParams{
		ProjectID:       pid,
		TemplateID:      tid,
		Subject:         baseSubject,
		Variables:       variablesJSON,
		HtmlFields:      htmlFieldsJSON,
		TotalRecipients: int32(total),
		NewsletterID:    broadcastNewsletter,
	})
	if err != nil {
		return SendResult{}, fmt.Errorf("create broadcast: %w", err)
	}

	type jobRow struct {
		SubscriberID   uuid.UUID `json:"subscriber_id"`
		RecipientEmail string    `json:"recipient_email"`
	}
	jobs := make([]jobRow, 0, total)
	for _, ref := range recipients {
		jobs = append(jobs, jobRow{SubscriberID: ref.ID, RecipientEmail: ref.Email})
	}
	jobsJSON, err := json.Marshal(jobs)
	if err != nil {
		return SendResult{}, fmt.Errorf("marshal jobs: %w", err)
	}

	if err := s.queries.BulkInsertBroadcastJobs(ctx, db.BulkInsertBroadcastJobsParams{
		BroadcastID: broadcast.ID,
		ProjectID:   pid,
		Jobs:        jobsJSON,
	}); err != nil {
		return SendResult{}, fmt.Errorf("enqueue broadcast jobs: %w", err)
	}

	slog.Info("broadcast enqueued", "broadcast_id", broadcast.ID, "jobs", total, "project_id", pid.String())
	bid := broadcast.ID
	return SendResult{Sent: total, BroadcastID: &bid}, nil
}

type BroadcastJobOutcome int

const (
	BroadcastJobOutcomeSent BroadcastJobOutcome = iota
	BroadcastJobOutcomeSuppressed
	BroadcastJobOutcomeBounced
	BroadcastJobOutcomeTransientError
)

func (s *EmailService) SendBroadcastJob(ctx context.Context, job db.BroadcastJob, broadcast db.Broadcast) (BroadcastJobOutcome, error) {
	project, err := s.queries.GetProjectByIDOnly(ctx, job.ProjectID)
	if err != nil {
		return BroadcastJobOutcomeTransientError, fmt.Errorf("project lookup: %w", err)
	}
	if !project.SmtpHost.Valid || !project.SmtpUser.Valid || !project.SmtpPasswordEncrypted.Valid {
		return BroadcastJobOutcomeTransientError, errors.New("smtp not configured")
	}

	template, err := s.queries.GetTemplateByID(ctx, db.GetTemplateByIDParams{ID: broadcast.TemplateID, ProjectID: job.ProjectID})
	if err != nil {
		return BroadcastJobOutcomeTransientError, fmt.Errorf("template lookup: %w", err)
	}
	if err := requireEmailTemplate(template); err != nil {
		return BroadcastJobOutcomeBounced, err
	}

	sub, err := s.queries.GetSubscriberByID(ctx, db.GetSubscriberByIDParams{ID: job.SubscriberID, ProjectID: job.ProjectID})
	if err != nil {
		return BroadcastJobOutcomeBounced, fmt.Errorf("subscriber not found: %w", err)
	}

	if s.suppressions != nil && s.suppressions.IsSuppressed(ctx, job.ProjectID, sub.Email) {
		s.logSuppressed(ctx, job.ProjectID, uuid.NullUUID{UUID: sub.ID, Valid: true}, uuid.NullUUID{UUID: broadcast.TemplateID, Valid: true}, broadcast.NewsletterID, sub.Email, broadcast.Subject, uuid.NullUUID{UUID: broadcast.ID, Valid: true})
		return BroadcastJobOutcomeSuppressed, nil
	}

	var customVars map[string]string
	if len(broadcast.Variables) > 0 {
		_ = json.Unmarshal(broadcast.Variables, &customVars)
	}

	var htmlFields []string
	if len(broadcast.HtmlFields) > 0 {
		_ = json.Unmarshal(broadcast.HtmlFields, &htmlFields)
	}
	htmlSet := stringSet(htmlFields)

	parts := ensureUnsubscribeFooter(bodyParts{html: template.HtmlBody, text: template.TextBody})
	subject := broadcast.Subject
	if subject == "" {
		subject = template.Subject
	}

	for k, v := range customVars {
		parts.html = strings.ReplaceAll(parts.html, "{{"+k+"}}", renderValue(v, htmlSet[k]))
		parts.text = strings.ReplaceAll(parts.text, "{{"+k+"}}", subjectValue(v, htmlSet[k]))
		subject = strings.ReplaceAll(subject, "{{"+k+"}}", subjectValue(v, htmlSet[k]))
	}

	parts.html = replaceCustomVariables(parts.html, sub, true)
	parts.text = replaceCustomVariables(parts.text, sub, false)
	subject = replaceCustomVariables(subject, sub, false)

	parts.html = replaceVariables(parts.html, sub)
	parts.text = replaceVariablesSimple(parts.text, sub)
	subject = replaceVariablesSimple(subject, sub)

	unsubURL := s.unsubURL(job.ProjectID.String(), sub.ID.String())
	logNewsletter := uuid.NullUUID{}
	if broadcast.NewsletterID.Valid {
		if newsletter, err := s.queries.GetNewsletterByID(ctx, db.GetNewsletterByIDParams{ID: broadcast.NewsletterID.UUID, ProjectID: job.ProjectID}); err == nil {
			unsubURL = s.unsubNewsletterURL(job.ProjectID.String(), sub.ID.String(), newsletter.ID.String())
			logNewsletter = broadcast.NewsletterID
			safeName := html.EscapeString(newsletter.Name)
			parts.html = strings.ReplaceAll(parts.html, "{{newsletter_name}}", safeName)
			parts.text = strings.ReplaceAll(parts.text, "{{newsletter_name}}", newsletter.Name)
			subject = strings.ReplaceAll(subject, "{{newsletter_name}}", newsletter.Name)
		}
	}
	parts.html = strings.ReplaceAll(parts.html, "{{unsubscribe_url}}", unsubURL)
	parts.text = strings.ReplaceAll(parts.text, "{{unsubscribe_url}}", unsubURL)

	sendErr := s.trackAndSend(ctx, project, job.ProjectID, uuid.NullUUID{UUID: sub.ID, Valid: true}, uuid.NullUUID{UUID: broadcast.TemplateID, Valid: true}, sub.Email, subject, parts, unsubURL, uuid.NullUUID{UUID: broadcast.ID, Valid: true}, logNewsletter)
	if sendErr == nil {
		return BroadcastJobOutcomeSent, nil
	}

	var bounce *BounceError
	if errors.As(sendErr, &bounce) {
		return BroadcastJobOutcomeBounced, sendErr
	}

	return BroadcastJobOutcomeTransientError, sendErr
}

func (s *EmailService) RecoverInProgressBroadcasts(ctx context.Context) error {
	if err := s.queries.ReconcileStuckBroadcasts(ctx); err != nil {
		return err
	}
	return s.queries.ReconcileCompletedCampaigns(ctx)
}

func (s *EmailService) ListBroadcasts(ctx context.Context, projectID string, limit, offset int32, statusFilter, newsletterFilter string) ([]db.Broadcast, int64, error) {
	if err := requireAuthorizedProject(ctx, projectID); err != nil {
		return nil, 0, err
	}
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return nil, 0, errors.New("invalid project id")
	}

	filterNewsletter := uuid.Nil
	if newsletterFilter != "" {
		if u, err := uuid.Parse(newsletterFilter); err == nil {
			filterNewsletter = u
		}
	}

	rows, err := s.queries.ListBroadcastsByProject(ctx, db.ListBroadcastsByProjectParams{
		ProjectID: pid,
		Limit:     limit,
		Offset:    offset,
		Column4:   strings.TrimSpace(statusFilter),
		Column5:   filterNewsletter,
	})
	if err != nil {
		return nil, 0, err
	}

	count, _ := s.queries.CountBroadcastsByProject(ctx, db.CountBroadcastsByProjectParams{
		ProjectID: pid,
		Column2:   strings.TrimSpace(statusFilter),
		Column3:   filterNewsletter,
	})
	return rows, count, nil
}

func (s *EmailService) SendDirect(ctx context.Context, projectID, to, subject, htmlBody string) error {
	if err := requireAuthorizedProject(ctx, projectID); err != nil {
		return err
	}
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

	if s.suppressions != nil && s.suppressions.IsSuppressed(ctx, pid, to) {
		s.logSuppressed(ctx, pid, uuid.NullUUID{}, uuid.NullUUID{}, uuid.NullUUID{}, to, subject, uuid.NullUUID{})
		return ErrRecipientSuppressed
	}

	return s.trackAndSend(ctx, project, pid, uuid.NullUUID{}, uuid.NullUUID{}, to, subject, bodyParts{html: htmlBody, text: htmlToText(htmlBody)}, "", uuid.NullUUID{}, uuid.NullUUID{})
}

func (s *EmailService) SendWithTemplate(ctx context.Context, projectID, templateID, to, subjectOverride string, variables map[string]string, htmlFields []string) error {
	if err := requireAuthorizedProject(ctx, projectID); err != nil {
		return err
	}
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

	tid, err := uuid.Parse(templateID)
	if err != nil {
		return errors.New("invalid template id")
	}

	template, err := s.queries.GetTemplateByID(ctx, db.GetTemplateByIDParams{ID: tid, ProjectID: pid})
	if err != nil {
		return errors.New("template not found")
	}
	if err := requireEmailTemplate(template); err != nil {
		return err
	}

	if s.suppressions != nil && s.suppressions.IsSuppressed(ctx, pid, to) {
		s.logSuppressed(ctx, pid, uuid.NullUUID{}, uuid.NullUUID{UUID: tid, Valid: true}, uuid.NullUUID{}, to, template.Subject, uuid.NullUUID{})
		return ErrRecipientSuppressed
	}

	parts := bodyParts{html: template.HtmlBody, text: template.TextBody}
	subject := template.Subject
	if subjectOverride != "" {
		subject = subjectOverride
	}
	htmlSet := stringSet(htmlFields)
	for key, val := range variables {
		parts.html = strings.ReplaceAll(parts.html, "{{"+key+"}}", renderValue(val, htmlSet[key]))
		parts.text = strings.ReplaceAll(parts.text, "{{"+key+"}}", subjectValue(val, htmlSet[key]))
		subject = strings.ReplaceAll(subject, "{{"+key+"}}", subjectValue(val, htmlSet[key]))
	}

	var unsubscribeURL string
	needsSubscriber := strings.Contains(parts.html, "{{unsubscribe_url}}") ||
		strings.Contains(parts.html, "{{custom.") || strings.Contains(subject, "{{custom.") ||
		strings.Contains(parts.html, "{{name}}") || strings.Contains(parts.html, "{{email}}") ||
		strings.Contains(parts.html, "{{subscriber_id}}") ||
		strings.Contains(subject, "{{name}}") || strings.Contains(subject, "{{email}}") ||
		strings.Contains(subject, "{{subscriber_id}}")
	if needsSubscriber {
		sub, err := s.queries.GetSubscriberByEmail(ctx, db.GetSubscriberByEmailParams{Email: to, ProjectID: pid})
		if err == nil {
			unsubscribeURL = s.unsubURL(pid.String(), sub.ID.String())
			parts.html = replaceCustomVariables(parts.html, sub, true)
			parts.text = replaceCustomVariables(parts.text, sub, false)
			subject = replaceCustomVariables(subject, sub, false)
			parts.html = replaceVariables(parts.html, sub)
			parts.text = replaceVariablesSimple(parts.text, sub)
			subject = replaceVariablesSimple(subject, sub)
		}
		parts.html = strings.ReplaceAll(parts.html, "{{unsubscribe_url}}", unsubscribeURL)
		parts.text = strings.ReplaceAll(parts.text, "{{unsubscribe_url}}", unsubscribeURL)
	}

	return s.trackAndSend(ctx, project, pid, uuid.NullUUID{}, uuid.NullUUID{UUID: tid, Valid: true}, to, subject, parts, unsubscribeURL, uuid.NullUUID{}, uuid.NullUUID{})
}

func (s *EmailService) logPending(ctx context.Context, projectID uuid.UUID, subscriberID, templateID uuid.NullUUID, toEmail, subject string, broadcastID, newsletterID uuid.NullUUID) uuid.UUID {
	logEntry, _ := s.queries.CreateEmailLog(ctx, db.CreateEmailLogParams{
		ProjectID:    projectID,
		SubscriberID: subscriberID,
		TemplateID:   templateID,
		ToEmail:      toEmail,
		Subject:      subject,
		Status:       "pending",
		BroadcastID:  broadcastID,
		NewsletterID: newsletterID,
	})
	s.cache.Delete(ctx, "stats:"+projectID.String())
	return logEntry.ID
}

func (s *EmailService) markLogStatus(ctx context.Context, projectID, logID uuid.UUID, status string, sendErr error) {
	if logID == uuid.Nil {
		return
	}
	errStr := sql.NullString{}
	if sendErr != nil {
		errStr = sql.NullString{String: sendErr.Error(), Valid: true}
	}
	s.queries.UpdateEmailLogStatus(ctx, db.UpdateEmailLogStatusParams{
		ID:     logID,
		Status: status,
		Error:  errStr,
	})
	s.cache.Delete(ctx, "stats:"+projectID.String())
}

func (s *EmailService) markLogFailed(ctx context.Context, projectID, logID uuid.UUID, sendErr error) {
	if sendErr == nil {
		return
	}
	s.markLogStatus(ctx, projectID, logID, "failed", sendErr)
}

func (s *EmailService) trackAndSend(ctx context.Context, project db.Project, projectID uuid.UUID, subscriberID, templateID uuid.NullUUID, to, subject string, parts bodyParts, unsubscribeURL string, broadcastID, newsletterID uuid.NullUUID) error {
	logID := s.logPending(ctx, projectID, subscriberID, templateID, to, subject, broadcastID, newsletterID)
	parts.html = normalizeColumns(parts.html)
	if strings.Contains(strings.ToLower(parts.html), "<style") {
		parts.html = inlineCSS(parts.html)
	}
	parts.html = s.injectTrackingPixel(parts.html, logID)
	parts.html = s.rewriteLinksForTracking(parts.html, logID)
	metrics.EmailAttempt()
	sendErr := s.sendSMTP(project, to, subject, parts, unsubscribeURL)
	if sendErr != nil {
		metrics.SMTPError(sendErr)
	}

	var bounce *BounceError
	if errors.As(sendErr, &bounce) {
		metrics.EmailFailed("bounce")
		s.markLogStatus(ctx, projectID, logID, "bounced", sendErr)
		if s.suppressions != nil {
			stage := bounce.Stage
			if stage == "" {
				stage = "rcpt"
			}
			source := fmt.Sprintf("smtp %d during %s: %s", bounce.Code, stage, bounce.Message)
			_, _ = s.suppressions.Add(ctx, projectID, to, SuppressionReasonBounce, source)
		}
		s.dispatchBounceEvent(ctx, projectID, logID, to, subject, bounce)
		return sendErr
	}

	if sendErr != nil {
		metrics.EmailFailed("error")
		s.markLogFailed(ctx, projectID, logID, sendErr)
		s.dispatchEmail(ctx, "email.failed", projectID, logID, to, subject, sendErr.Error())
	} else {
		metrics.EmailSent()
		s.markLogStatus(ctx, projectID, logID, "sent", nil)
		s.dispatchEmail(ctx, "email.sent", projectID, logID, to, subject, "")
	}
	return sendErr
}

func (s *EmailService) dispatchBounceEvent(ctx context.Context, projectID, logID uuid.UUID, to, subject string, bounce *BounceError) {
	if s.hooks == nil {
		return
	}
	s.hooks.Enqueue(ctx, webhooks.Event{
		Type:      "email.bounced",
		ProjectID: projectID,
		Data: map[string]any{
			"log_id":     logID.String(),
			"project_id": projectID.String(),
			"to_email":   to,
			"subject":    subject,
			"smtp_code":  bounce.Code,
			"reason":     bounce.Message,
		},
	})
}

func (s *EmailService) dispatchEmail(ctx context.Context, eventType string, projectID, logID uuid.UUID, to, subject, errMsg string) {
	if s.hooks == nil {
		return
	}
	data := map[string]any{
		"log_id":     logID.String(),
		"project_id": projectID.String(),
		"to_email":   to,
		"subject":    subject,
	}
	if errMsg != "" {
		data["error"] = errMsg
	}
	s.hooks.Enqueue(ctx, webhooks.Event{
		Type:      eventType,
		ProjectID: projectID,
		Data:      data,
	})
}
