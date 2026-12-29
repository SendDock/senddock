package richtext

import (
	"regexp"
	"strings"
	"sync"

	"github.com/microcosm-cc/bluemonday"
)

var (
	htmlPolicy  *bluemonday.Policy
	plainPolicy *bluemonday.Policy
	pagePolicy  *bluemonday.Policy
	once        sync.Once
)

func policies() (*bluemonday.Policy, *bluemonday.Policy, *bluemonday.Policy) {
	once.Do(func() {
		p := bluemonday.NewPolicy()
		p.AllowElements(
			"p", "br", "span", "div",
			"strong", "b", "em", "i", "u", "s",
			"ul", "ol", "li",
			"h1", "h2", "h3",
			"blockquote", "pre", "code",
			"hr",
		)
		p.AllowAttrs("href").OnElements("a")
		p.AllowStandardURLs()
		p.RequireNoFollowOnLinks(true)
		p.AddTargetBlankToFullyQualifiedLinks(true)
		p.RequireNoReferrerOnLinks(true)
		htmlPolicy = p
		plainPolicy = bluemonday.StrictPolicy()

		pg := bluemonday.NewPolicy()
		pg.AllowElements(
			"html", "head", "body", "title",
			"p", "br", "span", "div", "center", "section", "header", "footer", "main",
			"strong", "b", "em", "i", "u", "s", "small", "sub", "sup",
			"ul", "ol", "li",
			"h1", "h2", "h3", "h4", "h5", "h6",
			"blockquote", "pre", "code",
			"hr", "img",
			"table", "thead", "tbody", "tfoot", "tr", "td", "th", "caption",
			"font",
		)
		pg.AllowAttrs("href").OnElements("a")
		pg.AllowAttrs("src", "alt", "width", "height").OnElements("img")
		pg.AllowAttrs("colspan", "rowspan", "align", "valign", "width", "height", "bgcolor", "cellpadding", "cellspacing", "border").OnElements("table", "tr", "td", "th")
		pg.AllowAttrs("face", "size", "color").OnElements("font")
		pg.AllowAttrs("style").Globally()
		pg.AllowAttrs("class", "id").Globally()
		pg.AllowAttrs("charset", "name", "content").OnElements("meta")
		pg.AllowElements("meta")
		pg.AllowStandardURLs()
		pg.AllowDataURIImages()
		pagePolicy = pg
	})
	return htmlPolicy, plainPolicy, pagePolicy
}

func Sanitize(s string) string {
	html, _, _ := policies()
	return html.Sanitize(s)
}

func PlainText(s string) string {
	_, plain, _ := policies()
	return plain.Sanitize(s)
}

var (
	styleBlockRe   = regexp.MustCompile(`(?is)<style\b[^>]*>(.*?)</style>`)
	unsafeCSSRe    = regexp.MustCompile(`(?i)(javascript\s*:|vbscript\s*:|expression\s*\(|@import\b|behavior\s*:|-moz-binding\s*:)`)
)

func sanitizeCSSBlock(css string) string {
	cleaned := strings.ReplaceAll(css, "<", "")
	for {
		next := unsafeCSSRe.ReplaceAllString(cleaned, "")
		if next == cleaned {
			break
		}
		cleaned = next
	}
	return "<style>" + cleaned + "</style>"
}

func SanitizePage(s string) string {
	_, _, page := policies()

	matches := styleBlockRe.FindAllStringSubmatch(s, -1)
	stripped := styleBlockRe.ReplaceAllString(s, "")
	out := page.Sanitize(stripped)

	if len(matches) == 0 {
		return out
	}

	safeStyles := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) > 1 {
			safeStyles = append(safeStyles, sanitizeCSSBlock(m[1]))
		}
	}

	head := strings.Join(safeStyles, "\n")
	if idx := strings.Index(strings.ToLower(out), "</head>"); idx != -1 {
		return out[:idx] + head + out[idx:]
	}
	return head + out
}
