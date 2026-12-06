package tools

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/alixanderthegreat/gordi/internal/api"
)

// Search endpoints; variables so tests can point them at a local server.
var (
	braveSearchURL = "https://api.search.brave.com/res/v1/web/search"
	ddgLiteURL     = "https://lite.duckduckgo.com/lite/"
)

const ddgMaxBytes = 200 * 1024

// ddgLink finds a link to an outside page and its text on one line of DuckDuckGo Lite's HTML.
var ddgLink = regexp.MustCompile(`(?i)<a\s[^>]*href=["'](http[^"']*)["'][^>]*>(.*?)</a>`)

// WebResult is one hit, from either engine.
type WebResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"description"`
}

// WebSearchTool returns the definition of the web_search tool.
func WebSearchTool() api.Tool {
	return api.Tool{
		Name: "web_search",
		Description: "Search the web and return a numbered list of results, each with its title, URL and a snippet. " +
			"Use web_fetch to read a result in full.",
		InputSchema: api.InputSchema{
			Type: "object",
			Properties: map[string]api.Property{
				"query":       {Type: "string", Description: "What to search for."},
				"num_results": {Type: "integer", Description: "How many results to return, 1 to 20. Default 5."},
			},
			Required: []string{"query"},
		},
	}
}

// ExecuteWebSearch runs the web_search tool: Brave when BRAVE_API_KEY is set, else DuckDuckGo Lite.
func ExecuteWebSearch(input map[string]any) (string, error) {
	query, _ := input["query"].(string)
	if query == "" {
		return "", fmt.Errorf("web_search: query is required")
	}
	n, ok := intInput(input, "num_results")
	if !ok {
		n = 5
	}
	n = min(max(n, 1), 20)

	_, results, err := SearchWeb(query, n)
	if err != nil {
		return "", err
	}
	if len(results) == 0 {
		return "No results found.", nil
	}

	var b strings.Builder
	b.WriteString("Search results for: " + query)
	for i, r := range results {
		fmt.Fprintf(&b, "\n\n%d. %s\n   %s", i+1, r.Title, r.URL)
		if r.Snippet != "" {
			b.WriteString("\n   " + r.Snippet)
		}
	}
	return b.String(), nil
}

// SearchWeb asks Brave when BRAVE_API_KEY is set, else DuckDuckGo Lite, for n results, and names the engine it
// asked. The query leaves the machine: callers search the web only when asked to.
func SearchWeb(query string, n int) (engine string, results []WebResult, err error) {
	if key := os.Getenv("BRAVE_API_KEY"); key != "" {
		results, err = searchBrave(query, n, key)
		return "Brave", results, err
	}
	results, err = searchDDG(query, n)
	return "DuckDuckGo", results, err
}

func searchBrave(query string, n int, key string) ([]WebResult, error) {
	params := neturl.Values{"q": {query}, "count": {strconv.Itoa(n)}}
	req, err := http.NewRequest(http.MethodGet, braveSearchURL+"?"+params.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("web_search: brave: %v", err)
	}
	req.Header.Set("User-Agent", webUserAgent)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", key)
	resp, err := webClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("web_search: brave request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("web_search: brave returned status %d", resp.StatusCode)
	}
	var reply struct {
		Web struct {
			Results []WebResult `json:"results"`
		} `json:"web"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&reply); err != nil {
		return nil, fmt.Errorf("web_search: brave sent a reply that isn't valid JSON: %v", err)
	}
	results := reply.Web.Results
	if len(results) > n {
		results = results[:n]
	}
	return results, nil
}

func searchDDG(query string, n int) ([]WebResult, error) {
	form := neturl.Values{"q": {query}}
	req, err := http.NewRequest(http.MethodPost, ddgLiteURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("web_search: duckduckgo: %v", err)
	}
	req.Header.Set("User-Agent", webUserAgent)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := webClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("web_search: duckduckgo request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("web_search: duckduckgo returned status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, ddgMaxBytes))
	if err != nil {
		return nil, fmt.Errorf("web_search: reading duckduckgo reply: %v", err)
	}
	return parseDDGLite(string(body), n), nil
}

// parseDDGLite reads results line by line: a link line opens a result, and the next long
// line of plain text is its snippet.
func parseDDGLite(page string, n int) []WebResult {
	var results []WebResult
	var pending *WebResult
	sc := bufio.NewScanner(strings.NewReader(page))
	sc.Buffer(make([]byte, 0, 64*1024), ddgMaxBytes)
	for sc.Scan() && len(results) < n {
		line := sc.Text()
		if m := ddgLink.FindStringSubmatch(line); m != nil && !isDDGAddress(m[1]) {
			if title := visibleText(m[2]); title != "" {
				pending = &WebResult{Title: title, URL: m[1]}
				continue
			}
		}
		if pending == nil || strings.Contains(line, "<a ") {
			continue
		}
		if text := visibleText(line); len(text) > 20 {
			pending.Snippet = text
			results = append(results, *pending)
			pending = nil
		}
	}
	return results
}

// isDDGAddress reports whether a link points back at DuckDuckGo itself (ads, settings).
func isDDGAddress(link string) bool {
	u, err := neturl.Parse(link)
	if err != nil {
		return true
	}
	host := strings.ToLower(u.Hostname())
	return host == "duckduckgo.com" || strings.HasSuffix(host, ".duckduckgo.com")
}

// visibleText strips tags and surrounding space from a fragment of HTML.
func visibleText(s string) string {
	return strings.TrimSpace(anyTag.ReplaceAllString(s, ""))
}
