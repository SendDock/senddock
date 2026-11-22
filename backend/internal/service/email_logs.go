package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/senddock/senddock/internal/db"
)

type LogFilters struct {
	Status       string
	From         string
	To           string
	Search       string
	TemplateID   string
	NewsletterID string
}

func (f LogFilters) parse() (string, time.Time, time.Time, string, uuid.UUID, uuid.UUID) {
	var fromTime, toTime time.Time
	if f.From != "" {
		if t, err := time.Parse(time.RFC3339, f.From); err == nil {
			fromTime = t
		}
	}
	if f.To != "" {
		if t, err := time.Parse(time.RFC3339, f.To); err == nil {
			toTime = t
		}
	}
	tid := uuid.Nil
	if f.TemplateID != "" {
		if u, err := uuid.Parse(f.TemplateID); err == nil {
			tid = u
		}
	}
	nid := uuid.Nil
	if f.NewsletterID != "" {
		if u, err := uuid.Parse(f.NewsletterID); err == nil {
			nid = u
		}
	}
	return strings.TrimSpace(f.Status), fromTime, toTime, strings.TrimSpace(f.Search), tid, nid
}

func (f LogFilters) isEmpty() bool {
	status, fromT, toT, search, tid, nid := f.parse()
	return status == "" && fromT.IsZero() && toT.IsZero() && search == "" && tid == uuid.Nil && nid == uuid.Nil
}

func (s *EmailService) GetLogs(ctx context.Context, projectID string, limit, offset int32, filters LogFilters) ([]db.EmailLog, int64, error) {
	if err := requireAuthorizedProject(ctx, projectID); err != nil {
		return nil, 0, err
	}
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return nil, 0, errors.New("invalid project id")
	}

	if filters.isEmpty() {
		logs, err := s.queries.ListEmailLogsByProject(ctx, db.ListEmailLogsByProjectParams{
			ProjectID: pid,
			Limit:     limit,
			Offset:    offset,
		})
		if err != nil {
			return nil, 0, err
		}
		count, _ := s.queries.CountEmailLogsByProject(ctx, pid)
		return logs, count, nil
	}

	status, fromT, toT, search, tid, nid := filters.parse()

	logs, err := s.queries.ListEmailLogsByProjectFiltered(ctx, db.ListEmailLogsByProjectFilteredParams{
		ProjectID: pid,
		Limit:     limit,
		Offset:    offset,
		Column4:   status,
		Column5:   fromT,
		Column6:   toT,
		Column7:   search,
		Column8:   tid,
		Column9:   nid,
	})
	if err != nil {
		return nil, 0, err
	}

	count, _ := s.queries.CountEmailLogsByProjectFiltered(ctx, db.CountEmailLogsByProjectFilteredParams{
		ProjectID: pid,
		Column2:   status,
		Column3:   fromT,
		Column4:   toT,
		Column5:   search,
		Column6:   tid,
		Column7:   nid,
	})

	return logs, count, nil
}

func (s *EmailService) GetLogDetail(ctx context.Context, projectID, logID string) (db.EmailLog, []db.ListEmailClicksByLogRow, error) {
	if err := requireAuthorizedProject(ctx, projectID); err != nil {
		return db.EmailLog{}, nil, err
	}
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return db.EmailLog{}, nil, errors.New("invalid project id")
	}
	lid, err := uuid.Parse(logID)
	if err != nil {
		return db.EmailLog{}, nil, errors.New("invalid log id")
	}

	log, err := s.queries.GetEmailLog(ctx, db.GetEmailLogParams{ID: lid, ProjectID: pid})
	if err != nil {
		return db.EmailLog{}, nil, errors.New("log not found")
	}

	clicks, err := s.queries.ListEmailClicksByLog(ctx, lid)
	if err != nil {
		return log, nil, nil
	}
	return log, clicks, nil
}

func (s *EmailService) ExportLogs(ctx context.Context, projectID string, filters LogFilters) ([]db.EmailLog, error) {
	if err := requireAuthorizedProject(ctx, projectID); err != nil {
		return nil, err
	}
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return nil, errors.New("invalid project id")
	}
	status, fromT, toT, search, tid, nid := filters.parse()
	return s.queries.ListEmailLogsByProjectExport(ctx, db.ListEmailLogsByProjectExportParams{
		ProjectID: pid,
		Column2:   status,
		Column3:   fromT,
		Column4:   toT,
		Column5:   search,
		Column6:   tid,
		Column7:   nid,
	})
}

func (s *EmailService) GetStats(ctx context.Context, projectID string) (map[string]int64, error) {
	if err := requireAuthorizedProject(ctx, projectID); err != nil {
		return nil, err
	}
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return nil, errors.New("invalid project id")
	}

	cacheKey := "stats:" + projectID
	var cached map[string]int64
	if s.cache.Get(ctx, cacheKey, &cached) {
		return cached, nil
	}

	total, _ := s.queries.CountEmailLogsByProject(ctx, pid)
	sent, _ := s.queries.CountEmailLogsByStatus(ctx, db.CountEmailLogsByStatusParams{ProjectID: pid, Status: "sent"})
	failed, _ := s.queries.CountEmailLogsByStatus(ctx, db.CountEmailLogsByStatusParams{ProjectID: pid, Status: "failed"})
	bounced, _ := s.queries.CountEmailLogsByStatus(ctx, db.CountEmailLogsByStatusParams{ProjectID: pid, Status: "bounced"})
	suppressed, _ := s.queries.CountEmailLogsByStatus(ctx, db.CountEmailLogsByStatusParams{ProjectID: pid, Status: "suppressed"})
	opened, _ := s.queries.CountEmailLogsOpened(ctx, pid)

	stats := map[string]int64{
		"total":      total,
		"sent":       sent,
		"failed":     failed,
		"bounced":    bounced,
		"suppressed": suppressed,
		"opened":     opened,
	}

	s.cache.Set(ctx, cacheKey, stats, 30*time.Second)
	return stats, nil
}
