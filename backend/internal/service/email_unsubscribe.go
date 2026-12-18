package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/senddock/senddock/internal/db"
	"github.com/senddock/senddock/internal/webhooks"
)

func signUnsubWithSecret(secret, projectID, subscriberID string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(projectID + ":" + subscriberID))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *EmailService) signUnsub(projectID, subscriberID string) string {
	return signUnsubWithSecret(s.encSecret, projectID, subscriberID)
}

func (s *EmailService) verifyUnsubToken(projectID, subscriberID, token string) bool {
	if hmac.Equal([]byte(signUnsubWithSecret(s.encSecret, projectID, subscriberID)), []byte(token)) {
		return true
	}
	if s.prevSignSecret != "" {
		return hmac.Equal([]byte(signUnsubWithSecret(s.prevSignSecret, projectID, subscriberID)), []byte(token))
	}
	return false
}

func (s *EmailService) unsubURL(projectID, subscriberID string) string {
	return fmt.Sprintf("%s/unsubscribe/%s/%s?t=%s", s.publicURL(), projectID, subscriberID, s.signUnsub(projectID, subscriberID))
}

func signUnsubNewsletterWithSecret(secret, projectID, subscriberID, newsletterID string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(projectID + ":" + subscriberID + ":" + newsletterID))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *EmailService) signUnsubNewsletter(projectID, subscriberID, newsletterID string) string {
	return signUnsubNewsletterWithSecret(s.encSecret, projectID, subscriberID, newsletterID)
}

func (s *EmailService) verifyUnsubNewsletterToken(projectID, subscriberID, newsletterID, token string) bool {
	if hmac.Equal([]byte(signUnsubNewsletterWithSecret(s.encSecret, projectID, subscriberID, newsletterID)), []byte(token)) {
		return true
	}
	if s.prevSignSecret != "" {
		return hmac.Equal([]byte(signUnsubNewsletterWithSecret(s.prevSignSecret, projectID, subscriberID, newsletterID)), []byte(token))
	}
	return false
}

func (s *EmailService) unsubNewsletterURL(projectID, subscriberID, newsletterID string) string {
	return fmt.Sprintf("%s/unsubscribe/%s/%s?n=%s&t=%s", s.publicURL(), projectID, subscriberID, newsletterID, s.signUnsubNewsletter(projectID, subscriberID, newsletterID))
}

type UnsubscribeContext struct {
	ProjectName    string
	Email          string
	NewsletterID   string
	NewsletterName string
	AllToken       string
	PageHTML       string
}

func (s *EmailService) verifyAnyUnsubToken(projectID, subscriberID, newsletterID, token string) bool {
	if newsletterID != "" {
		return s.verifyUnsubNewsletterToken(projectID, subscriberID, newsletterID, token)
	}
	return s.verifyUnsubToken(projectID, subscriberID, token)
}

func (s *EmailService) ResolveUnsubscribe(ctx context.Context, projectID, subscriberID, newsletterID, token string) (UnsubscribeContext, error) {
	if !s.verifyAnyUnsubToken(projectID, subscriberID, newsletterID, token) {
		return UnsubscribeContext{}, errors.New("invalid token")
	}

	sid, err := uuid.Parse(subscriberID)
	if err != nil {
		return UnsubscribeContext{}, errors.New("invalid subscriber id")
	}

	pid, err := uuid.Parse(projectID)
	if err != nil {
		return UnsubscribeContext{}, errors.New("invalid project id")
	}

	sub, err := s.queries.GetSubscriberByID(ctx, db.GetSubscriberByIDParams{ID: sid, ProjectID: pid})
	if err != nil {
		return UnsubscribeContext{}, errors.New("subscriber not found")
	}

	project, err := s.queries.GetProjectByIDOnly(ctx, pid)
	if err != nil {
		return UnsubscribeContext{}, errors.New("project not found")
	}

	result := UnsubscribeContext{ProjectName: project.Name, Email: sub.Email}
	if project.UnsubscribeTemplateID.Valid {
		if template, err := s.queries.GetTemplateByID(ctx, db.GetTemplateByIDParams{ID: project.UnsubscribeTemplateID.UUID, ProjectID: pid}); err == nil && template.Type == "page" && strings.TrimSpace(template.HtmlBody) != "" {
			result.PageHTML = template.HtmlBody
		}
	}
	if newsletterID != "" {
		if nid, err := uuid.Parse(newsletterID); err == nil {
			if newsletter, err := s.queries.GetNewsletterByID(ctx, db.GetNewsletterByIDParams{ID: nid, ProjectID: pid}); err == nil {
				result.NewsletterID = newsletter.ID.String()
				result.NewsletterName = newsletter.Name
				result.AllToken = s.signUnsub(projectID, subscriberID)
			} else if errors.Is(err, sql.ErrNoRows) {
				result.NewsletterID = newsletterID
			}
		}
	}
	return result, nil
}

func (s *EmailService) Unsubscribe(ctx context.Context, projectID, subscriberID, newsletterID, token string) (UnsubscribeContext, error) {
	uctx, err := s.ResolveUnsubscribe(ctx, projectID, subscriberID, newsletterID, token)
	if err != nil {
		return UnsubscribeContext{}, err
	}

	sid, err := uuid.Parse(subscriberID)
	if err != nil {
		return UnsubscribeContext{}, errors.New("invalid subscriber id")
	}

	pid, err := uuid.Parse(projectID)
	if err != nil {
		return UnsubscribeContext{}, errors.New("invalid project id")
	}

	if uctx.NewsletterID != "" && uctx.NewsletterName != "" {
		if _, err := s.unsubscribeFromNewsletter(ctx, pid, sid, uctx.NewsletterID); err != nil {
			return UnsubscribeContext{}, err
		}
		return uctx, nil
	}

	sub, err := s.queries.UpdateSubscriberStatus(ctx, db.UpdateSubscriberStatusParams{
		ID:        sid,
		ProjectID: pid,
		Status:    "unsubscribed",
		Column4:   "unsubscribed",
	})
	if err != nil {
		return UnsubscribeContext{}, err
	}
	if s.suppressions != nil {
		_, _ = s.suppressions.Add(ctx, pid, sub.Email, SuppressionReasonUnsubscribe, "unsubscribe link click")
	}
	if s.hooks != nil {
		s.hooks.Enqueue(ctx, webhooks.Event{
			Type:      "subscriber.unsubscribed",
			ProjectID: pid,
			Data: map[string]any{
				"subscriber_id": sub.ID.String(),
				"project_id":    pid.String(),
				"email":         sub.Email,
				"name":          sub.Name,
				"status":        "unsubscribed",
			},
		})
	}
	return uctx, nil
}

func (s *EmailService) unsubscribeFromNewsletter(ctx context.Context, pid, sid uuid.UUID, newsletterID string) (bool, error) {
	nid, err := uuid.Parse(newsletterID)
	if err != nil {
		return false, errors.New("invalid newsletter id")
	}
	newsletter, err := s.queries.GetNewsletterByID(ctx, db.GetNewsletterByIDParams{ID: nid, ProjectID: pid})
	if err != nil {
		return false, nil
	}
	sub, err := s.queries.GetSubscriberByID(ctx, db.GetSubscriberByIDParams{ID: sid, ProjectID: pid})
	if err != nil {
		return false, errors.New("subscriber not found")
	}
	if err := s.queries.MarkNewsletterUnsubscribed(ctx, db.MarkNewsletterUnsubscribedParams{
		SubscriberID: sid,
		NewsletterID: nid,
		ProjectID:    pid,
	}); err != nil {
		return false, err
	}
	if s.hooks != nil {
		s.hooks.Enqueue(ctx, webhooks.Event{
			Type:      "subscriber.newsletter_unsubscribed",
			ProjectID: pid,
			Data: map[string]any{
				"subscriber_id":   sub.ID.String(),
				"project_id":      pid.String(),
				"newsletter_id":   newsletter.ID.String(),
				"newsletter_name": newsletter.Name,
				"email":           sub.Email,
				"name":            sub.Name,
			},
		})
	}
	return true, nil
}
