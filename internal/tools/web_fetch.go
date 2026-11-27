package tools

import (
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// webUserAgent is what the network tools call themselves.
const webUserAgent = "gordi-agent"

// webClient is shared by web_fetch and web_search.
var webClient = &http.Client{Timeout: 15 * time.Second}

const defaultFetchBytes = 51200

var (
	scriptOrStyle = regexp.MustCompile(`(?is)<script\b.*?</script\s*>|<style\b.*?</style\s*>`)
	breakingTag   = regexp.MustCompile(`(?i)<(?:br|p|div|h[1-6]|li|tr|blockquote)\b[^>]*>`)
	anyTag        = regexp.MustCompile(`<[^>]*>`)
	blankRun      = regexp.MustCompile(`[ \t]+`)
	manyBreaks    = regexp.MustCompile(`\n{3,}`)
	entityDecoder = strings.NewReplacer(
		"&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'", "&nbsp;", " ",
	)
)

// WebFetchTool returns the definition of the web_fetch tool.
func WebFetchTool() api.Tool {
	return api.Tool{
		Name: "web_fetch",
		Description: "Fetch a web page with a GET request and return its text, with scripts, styles and tags stripped. " +
			"Only the first max_bytes of the body are read.",
		InputSchema: api.InputSchema{
			Type: "object",
			Properties: map[string]api.Property{
				"url":       {Type: "string", Description: "The full URL to fetch, including http:// or https://."},
				"max_bytes": {Type: "integer", Description: "The most bytes of the body to read. Default 51200."},
			},
			Required: []string{"url"},
		},
	}
}

// ExecuteWebFetch runs the web_fetch tool.
func ExecuteWebFetch(input map[string]any) (string, error) {
	url, _ := input["url"].(string)
	if url == "" {
		return "", fmt.Errorf("web_fetch: url is required")
	}
	limit, ok := intInput(input, "max_bytes")
	if !ok || limit <= 0 {
		limit = defaultFetchBytes
	}

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("web_fetch: bad url %q: %v", url, err)
	}
	req.Header.Set("User-Agent", webUserAgent)
	resp, err := webClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("web_fetch: request to %s failed: %v", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("web_fetch: status %d from %s", resp.StatusCode, url)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)))
	if err != nil {
		return "", fmt.Errorf("web_fetch: reading %s: %v", url, err)
	}
	return "URL: " + url + "\n\n" + htmlToText(string(body)), nil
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
