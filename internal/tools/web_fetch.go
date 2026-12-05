package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// webUserAgent is what the network tools call themselves.
const webUserAgent = "gordi-agent"

// webClient is shared by web_fetch and web_search.
var webClient = &http.Client{Timeout: 15 * time.Second}

const (
	// maxFetchBody is the most of a body web_fetch reads over plain HTTP.
	maxFetchBody = 2 << 20
	// defaultFetchChars is the text web_fetch returns at once; offset pages through the rest.
	defaultFetchChars = 20000
	// maxFetchChars caps max_chars.
	maxFetchChars = 100000
	// maxListedScripts is how many script URLs the header lists.
	maxListedScripts = 20
)

var (
	scriptOrStyle = regexp.MustCompile(`(?is)<script\b.*?</script\s*>|<style\b.*?</style\s*>`)
	breakingTag   = regexp.MustCompile(`(?i)<(?:br|p|div|h[1-6]|li|tr|blockquote)\b[^>]*>`)
	anyTag        = regexp.MustCompile(`<[^>]*>`)
	blankRun      = regexp.MustCompile(`[ \t]+`)
	manyBreaks    = regexp.MustCompile(`\n{3,}`)
	mainRegion    = regexp.MustCompile(`(?is)<main\b[^>]*>(.*?)</main\s*>`)
	articleRegion = regexp.MustCompile(`(?is)<article\b[^>]*>(.*?)</article\s*>`)
	entityDecoder = strings.NewReplacer(
		"&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'", "&nbsp;", " ",
	)
)

// renderedPage is what a browser saw: the text of the chosen region after the page's scripts ran.
type renderedPage struct {
	URL     string   // where it ended up, after redirects
	Title   string   //
	Text    string   // the innerText of the selector, else main/article/[role=main], else the body
	Scripts []string // the page's script URLs, in document order; inline scripts are not listed
	Inline  int      // how many inline scripts it has
}

// renderer renders a page in a browser. It returns errNoBrowser when there is none to run.
type renderer func(ctx context.Context, url, selector string) (renderedPage, error)

// renderPage is the renderer web_fetch uses; tests replace it.
var renderPage renderer = browserRender

// WebFetchTool returns the definition of the web_fetch tool.
func WebFetchTool() api.Tool {
	return api.Tool{
		Name: "web_fetch",
		Description: "Fetch a web page and return its readable text. The page is rendered in a headless browser, so " +
			"pages built by JavaScript work, and the text comes from the page's main content (or a CSS selector). " +
			"The header lists the page's script URLs; fetch one with raw=true to read it. Long text comes in parts: " +
			"the header says which characters you got and the offset to continue from. raw=true returns any URL's " +
			"body exactly as served (HTML source, JavaScript, JSON), without rendering.",
		InputSchema: api.InputSchema{
			Type: "object",
			Properties: map[string]api.Property{
				"url":       {Type: "string", Description: "The full URL to fetch, http:// or https://."},
				"selector":  {Type: "string", Description: "A CSS selector whose text to return instead of the main content."},
				"offset":    {Type: "integer", Description: "The character to start from, to continue a long page. Default 0."},
				"max_chars": {Type: "integer", Description: "The most characters to return. Default 20000, at most 100000."},
				"raw":       {Type: "boolean", Description: "Return the body as served, without rendering or stripping tags."},
			},
			Required: []string{"url"},
		},
	}
}

// ExecuteWebFetch runs the web_fetch tool.
func ExecuteWebFetch(input map[string]any) (string, error) {
	raw, _ := input["url"].(string)
	if raw == "" {
		return "", fmt.Errorf("web_fetch: url is required")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("web_fetch: %q is not an http:// or https:// URL", raw)
	}
	offset, _ := intInput(input, "offset")
	if offset < 0 {
		offset = 0
	}
	limit, ok := intInput(input, "max_chars")
	if !ok || limit <= 0 {
		limit = defaultFetchChars
	}
	if limit > maxFetchChars {
		limit = maxFetchChars
	}
	selector, _ := input["selector"].(string)
	asServed, _ := input["raw"].(bool)

	var head []string
	var text string
	if asServed {
		body, ctype, err := httpGet(raw)
		if err != nil {
			return "", err
		}
		head = append(head, "URL: "+raw, "Raw: the body as served ("+ctype+")")
		text = body
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), renderTimeout)
		p, rerr := renderPage(ctx, raw, selector)
		cancel()
		if errors.Is(rerr, errSelector) {
			return "", rerr
		}
		if rerr == nil {
			head = append(head, "URL: "+p.URL)
			if p.Title != "" {
				head = append(head, "Title: "+p.Title)
			}
			head = append(head, "Rendered: yes")
			if s := scriptsLine(p.Scripts, p.Inline); s != "" {
				head = append(head, s)
			}
			text = p.Text
		} else {
			body, ctype, err := httpGet(raw)
			if err != nil {
				return "", err
			}
			head = append(head, "URL: "+raw, "Rendered: no ("+rerr.Error()+"); the text is the HTML with tags stripped")
			if isHTML(ctype) {
				text = htmlToText(mainHTML(body))
			} else {
				text = body
			}
		}
	}
	part, line := window(text, offset, limit)
	head = append(head, line)
	return strings.Join(head, "\n") + "\n\n" + part, nil
}

// httpGet reads up to maxFetchBody of url's body, with its media type.
func httpGet(raw string) (string, string, error) {
	req, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		return "", "", fmt.Errorf("web_fetch: bad url %q: %v", raw, err)
	}
	req.Header.Set("User-Agent", webUserAgent)
	resp, err := webClient.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("web_fetch: request to %s failed: %v", raw, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", "", fmt.Errorf("web_fetch: status %d from %s", resp.StatusCode, raw)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchBody))
	if err != nil {
		return "", "", fmt.Errorf("web_fetch: reading %s: %v", raw, err)
	}
	ctype := "unknown type"
	if mt, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type")); err == nil {
		ctype = mt
	}
	return string(body), ctype, nil
}

func isHTML(ctype string) bool {
	return ctype == "text/html" || ctype == "application/xhtml+xml" || ctype == "unknown type"
}

// mainHTML is the page's <main>, else its first <article>, else all of it.
func mainHTML(s string) string {
	if m := mainRegion.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	if m := articleRegion.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return s
}

// window is limit characters of text from offset, and the header line that says which they are.
func window(text string, offset, limit int) (string, string) {
	r := []rune(text)
	total := len(r)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	line := fmt.Sprintf("Text: characters %d-%d of %d", offset, end, total)
	if end < total {
		line += fmt.Sprintf("; continue with offset=%d", end)
	}
	return string(r[offset:end]), line
}

// scriptsLine names the page's scripts for the header, or "" when it has none.
func scriptsLine(srcs []string, inline int) string {
	if len(srcs) == 0 && inline == 0 {
		return ""
	}
	line := fmt.Sprintf("Scripts: %d from URLs, %d inline", len(srcs), inline)
	shown := srcs
	if len(shown) > maxListedScripts {
		shown = shown[:maxListedScripts]
	}
	for _, s := range shown {
		line += "\n  " + s
	}
	if len(srcs) > len(shown) {
		line += fmt.Sprintf("\n  ... and %d more", len(srcs)-len(shown))
	}
	return line
}

// htmlToText turns HTML (or plain text) into readable lines.
func htmlToText(s string) string {
	s = scriptOrStyle.ReplaceAllString(s, "")
	s = breakingTag.ReplaceAllString(s, "\n")
	s = anyTag.ReplaceAllString(s, "")
	s = entityDecoder.Replace(s)
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(blankRun.ReplaceAllString(l, " "))
	}
	s = strings.Join(lines, "\n")
	s = manyBreaks.ReplaceAllString(s, "\n\n")
	return strings.TrimSpace(s)
}
