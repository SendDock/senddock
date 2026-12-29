package service

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/google/uuid"
	"github.com/senddock/senddock/internal/db"
	"github.com/senddock/senddock/internal/richtext"
	premailer "github.com/vanng822/go-premailer/premailer"
)

const unsubscribeFooter = `<hr style="margin:32px 0 16px;border:none;border-top:1px solid #e5e5e5"><p style="font-size:12px;color:#888;text-align:center;font-family:Arial,sans-serif;line-height:1.5">Don't want to receive these emails? <a href="{{unsubscribe_url}}" style="color:#888;text-decoration:underline">Unsubscribe</a>.</p>`

const unsubscribeFooterText = "\n\nDon't want to receive these emails? Unsubscribe: {{unsubscribe_url}}"

type bodyParts struct {
	html string
	text string
}

func IsPublicURLReachable(rawURL string) bool {
	if rawURL == "" {
		return false
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return false
	}
	if host == "localhost" || strings.HasPrefix(host, "127.") || host == "::1" || host == "0.0.0.0" {
		return false
	}
	return true
}

func ensureUnsubscribeFooter(parts bodyParts) bodyParts {
	if strings.Contains(parts.html, "{{unsubscribe_url}}") {
		return parts
	}

	if idx := strings.LastIndex(strings.ToLower(parts.html), "</body>"); idx != -1 {
		parts.html = parts.html[:idx] + unsubscribeFooter + parts.html[idx:]
	} else {
		parts.html += unsubscribeFooter
	}

	if parts.text != "" {
		parts.text += unsubscribeFooterText
	}
	return parts
}

func (s *EmailService) injectTrackingPixel(body string, logID uuid.UUID) string {
	pixel := fmt.Sprintf(`<img src="%s/t/%s.gif" width="1" height="1" style="display:none" />`, s.publicURL(), logID.String())
	if strings.Contains(body, "</body>") {
		return strings.Replace(body, "</body>", pixel+"</body>", 1)
	}
	return body + pixel
}

func signClickWithSecret(secret, logID, rawURL string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(logID + ":" + rawURL))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))[:22]
}

func (s *EmailService) signClickToken(logID, rawURL string) string {
	return signClickWithSecret(s.encSecret, logID, rawURL)
}

func (s *EmailService) verifyClickToken(logID, rawURL, token string) bool {
	if hmac.Equal([]byte(signClickWithSecret(s.encSecret, logID, rawURL)), []byte(token)) {
		return true
	}
	if s.prevSignSecret != "" {
		return hmac.Equal([]byte(signClickWithSecret(s.prevSignSecret, logID, rawURL)), []byte(token))
	}
	return false
}

func (s *EmailService) clickURL(logID uuid.UUID, rawURL string) string {
	encoded := base64.RawURLEncoding.EncodeToString([]byte(rawURL))
	sig := s.signClickToken(logID.String(), rawURL)
	return fmt.Sprintf("%s/c/%s/%s.%s", s.publicURL(), logID.String(), encoded, sig)
}

func shortURLHash(rawURL string) string {
	h := sha256.Sum256([]byte(rawURL))
	return base64.RawURLEncoding.EncodeToString(h[:])[:16]
}

func (s *EmailService) ClickURLHash(rawURL string) string {
	return shortURLHash(rawURL)
}

func (s *EmailService) DecodeClickURL(encoded string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (s *EmailService) VerifyClickToken(logID, rawURL, token string) bool {
	return s.verifyClickToken(logID, rawURL, token)
}

func (s *EmailService) rewriteLinksForTracking(body string, logID uuid.UUID) string {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(body))
	if err != nil {
		return body
	}
	doc.Find("a").Each(func(_ int, sel *goquery.Selection) {
		href, ok := sel.Attr("href")
		if !ok {
			return
		}
		trimmed := strings.TrimSpace(href)
		if trimmed == "" {
			return
		}
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "#") || strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "tel:") {
			return
		}
		if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
			return
		}
		if strings.HasPrefix(trimmed, s.publicURL()+"/unsubscribe/") || strings.HasPrefix(trimmed, s.publicURL()+"/c/") || strings.HasPrefix(trimmed, s.publicURL()+"/t/") {
			return
		}
		sel.SetAttr("href", s.clickURL(logID, trimmed))
	})
	out, err := doc.Html()
	if err != nil {
		return body
	}
	return out
}

func headerSafe(value string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(value)
}

func buildMIME(from, to, subject, unsubscribeURL string, parts bodyParts) []byte {
	boundary := ""
	contentType := "text/html; charset=UTF-8"
	if parts.text != "" {
		boundary = mimeBoundary(parts)
		contentType = fmt.Sprintf("multipart/alternative; boundary=\"%s\"", boundary)
	}

	headers := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: %s\r\n",
		headerSafe(from), headerSafe(to), headerSafe(subject), contentType)
	if unsubscribeURL != "" {
		headers += fmt.Sprintf("List-Unsubscribe: <%s>\r\nList-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n", headerSafe(unsubscribeURL))
	}

	if boundary == "" {
		return []byte(headers + "\r\n" + parts.html)
	}

	var message strings.Builder
	message.WriteString(headers)
	message.WriteString("\r\n--")
	message.WriteString(boundary)
	message.WriteString("\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n")
	message.WriteString(parts.text)
	message.WriteString("\r\n--")
	message.WriteString(boundary)
	message.WriteString("\r\nContent-Type: text/html; charset=UTF-8\r\n\r\n")
	message.WriteString(parts.html)
	message.WriteString("\r\n--")
	message.WriteString(boundary)
	message.WriteString("--\r\n")

	return []byte(message.String())
}

func mimeBoundary(parts bodyParts) string {
	for attempt := 0; attempt < 8; attempt++ {
		random := make([]byte, 18)
		if _, err := rand.Read(random); err != nil {
			break
		}
		boundary := "=_senddock_" + hex.EncodeToString(random)
		if !strings.Contains(parts.html, boundary) && !strings.Contains(parts.text, boundary) {
			return boundary
		}
	}
	return "=_senddock_alternative"
}

func stringSet(keys []string) map[string]bool {
	if len(keys) == 0 {
		return nil
	}
	set := make(map[string]bool, len(keys))
	for _, k := range keys {
		set[k] = true
	}
	return set
}

func renderValue(val string, asHTML bool) string {
	if asHTML {
		return richtext.Sanitize(val)
	}
	return html.EscapeString(val)
}

func subjectValue(val string, asHTML bool) string {
	if asHTML {
		return richtext.PlainText(val)
	}
	return val
}

func replaceVariables(body string, sub db.Subscriber) string {
	r := strings.NewReplacer(
		"{{name}}", html.EscapeString(sub.Name),
		"{{email}}", html.EscapeString(sub.Email),
		"{{subscriber_id}}", sub.ID.String(),
	)
	return r.Replace(body)
}

func replaceVariablesSimple(text string, sub db.Subscriber) string {
	r := strings.NewReplacer(
		"{{name}}", sub.Name,
		"{{email}}", sub.Email,
		"{{subscriber_id}}", sub.ID.String(),
	)
	return r.Replace(text)
}

func replaceCustomVariables(text string, sub db.Subscriber, escape bool) string {
	if len(sub.Metadata) == 0 || !strings.Contains(text, "{{custom.") {
		return text
	}
	var fields map[string]any
	if err := json.Unmarshal(sub.Metadata, &fields); err != nil {
		return text
	}
	for key, value := range fields {
		rendered := fmt.Sprintf("%v", value)
		if escape {
			rendered = html.EscapeString(rendered)
		}
		text = strings.ReplaceAll(text, "{{custom."+key+"}}", rendered)
	}
	return text
}

func normalizeColumns(body string) string {
	if !strings.Contains(body, "data-columns") {
		return body
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(body))
	if err != nil {
		return body
	}
	doc.Find("div[data-columns]").Each(func(_ int, sel *goquery.Selection) {
		wrapperStyle, _ := sel.Attr("style")
		wrapperStyle = strings.ReplaceAll(wrapperStyle, "display: table;", "")
		wrapperStyle = strings.ReplaceAll(wrapperStyle, "display:table;", "")

		var sb strings.Builder
		sb.WriteString(`<table role="presentation" cellpadding="0" cellspacing="0"`)
		if s := strings.TrimSpace(wrapperStyle); s != "" {
			sb.WriteString(` style="`)
			sb.WriteString(s)
			sb.WriteByte('"')
		}
		sb.WriteString("><tr>")

		sel.Children().Each(func(_ int, cell *goquery.Selection) {
			style, _ := cell.Attr("style")
			style = strings.ReplaceAll(style, "display: table-cell;", "")
			style = strings.ReplaceAll(style, "display:table-cell;", "")
			sb.WriteString("<td")
			if s := strings.TrimSpace(style); s != "" {
				sb.WriteString(` style="`)
				sb.WriteString(s)
				sb.WriteByte('"')
			}
			sb.WriteString(">")
			if inner, err := cell.Html(); err == nil {
				sb.WriteString(inner)
			}
			sb.WriteString("</td>")
		})

		sb.WriteString("</tr></table>")
		sel.ReplaceWithHtml(sb.String())
	})
	out, err := doc.Html()
	if err != nil {
		return body
	}
	return out
}

func inlineCSS(html string) string {
	prem, err := premailer.NewPremailerFromString(html, premailer.NewOptions())
	if err != nil {
		return html
	}
	result, err := prem.Transform()
	if err != nil {
		return html
	}
	return result
}
