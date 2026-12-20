package analytics

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/senddock/senddock/pkg/segments"
)

func parseWindow(w http.ResponseWriter, r *http.Request) (from, to time.Time, granularity string, ok bool) {
	now := time.Now().UTC()
	to = now
	from = now.AddDate(0, 0, -30)

	if v := r.URL.Query().Get("range_days"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 3650 {
			from = to.AddDate(0, 0, -n)
		}
	}
	if v := r.URL.Query().Get("from"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			from = t.UTC()
		}
	}
	if v := r.URL.Query().Get("to"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			to = t.UTC()
		}
	}
	if !to.After(from) {
		writeError(w, http.StatusBadRequest, "to must be after from")
		return time.Time{}, time.Time{}, "", false
	}

	granularity = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("granularity")))
	switch granularity {
	case "hour", "day", "week", "month":
	case "", "auto":
		granularity = autoGranularity(from, to)
	default:
		writeError(w, http.StatusBadRequest, "granularity must be one of: hour, day, week, month, auto")
		return time.Time{}, time.Time{}, "", false
	}

	return from, to, granularity, true
}

func (h *Handler) parseSegmentParam(w http.ResponseWriter, r *http.Request, projectID string) ([]uuid.UUID, string, bool) {
	segmentID := strings.TrimSpace(r.URL.Query().Get("segment_id"))
	if segmentID == "" {
		return nil, "", true
	}
	ids, err := h.segmentSubscriberIDs(r.Context(), projectID, segmentID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "segment not found")
			return nil, "", false
		}
		if errors.Is(err, segments.ErrInvalidPredicate) {
			writeError(w, http.StatusBadRequest, err.Error())
			return nil, "", false
		}
		writeError(w, http.StatusBadRequest, "invalid segment_id")
		return nil, "", false
	}
	return ids, segmentID, true
}
