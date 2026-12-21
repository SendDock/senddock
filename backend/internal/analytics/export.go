package analytics

import (
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

func (h *Handler) Export(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.authorizedProjectFromRequest(w, r)
	if !ok {
		return
	}

	q := r.URL.Query()
	var fromPtr, toPtr *time.Time
	if q.Get("from") != "" || q.Get("to") != "" || q.Get("range_days") != "" {
		from, to, _, valid := parseWindow(w, r)
		if !valid {
			return
		}
		fromPtr = &from
		toPtr = &to
	}

	newsletterID := strings.TrimSpace(q.Get("newsletter_id"))
	if newsletterID != "" {
		if _, err := uuid.Parse(newsletterID); err != nil {
			writeError(w, http.StatusBadRequest, "invalid newsletter_id")
			return
		}
	}

	subIDs, _, ok := h.parseSegmentParam(w, r, projectID)
	if !ok {
		return
	}

	query, args := buildCampaignQuery(projectID, fromPtr, toPtr, newsletterID, subIDs, 5000)
	rows, err := h.db.QueryContext(r.Context(), query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to export campaigns")
		return
	}
	defer rows.Close()

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="senddock-campaigns-`+time.Now().UTC().Format("2006-01-02")+`.csv"`)

	cw := csv.NewWriter(w)
	defer cw.Flush()
	_ = cw.Write([]string{
		"broadcast_id", "subject", "status", "started_at", "finished_at",
		"total_recipients", "sent", "failed", "bounced", "opened", "clicked",
		"acceptance_pct", "bounce_rate_pct", "open_rate_pct", "click_rate_pct", "click_to_open_pct",
	})

	for rows.Next() {
		c, err := scanCampaign(rows)
		if err != nil {
			return
		}
		_ = cw.Write([]string{
			c.BroadcastID, csvSafeCell(c.Subject), c.Status, c.StartedAt, c.FinishedAt,
			strconv.FormatInt(c.TotalRecipients, 10),
			strconv.FormatInt(c.Sent, 10), strconv.FormatInt(c.Failed, 10), strconv.FormatInt(c.Bounced, 10),
			strconv.FormatInt(c.Opened, 10), strconv.FormatInt(c.Clicked, 10),
			pct(c.AcceptancePct), pct(c.BounceRatePct), pct(c.OpenRatePct), pct(c.ClickRatePct), pct(c.ClickToOpenPct),
		})
	}
}

func csvSafeCell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

func pct(v float64) string {
	return strconv.FormatFloat(v, 'f', 2, 64)
}
