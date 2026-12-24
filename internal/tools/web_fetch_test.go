package tools

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// fakeRender makes renderPage return p (or err) and records what it was asked.
func fakeRender(t *testing.T, p renderedPage, err error) *[]string {
	t.Helper()
	var asked []string
	old := renderPage
	renderPage = func(_ context.Context, url, selector string) (renderedPage, error) {
		asked = append(asked, url+"|"+selector)
		return p, err
	}
	t.Cleanup(func() { renderPage = old })
	return &asked
}

func pageServer(t *testing.T) (*httptest.Server, *string) {
	t.Helper()
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		switch r.URL.Path {
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, "<html><head><STYLE>body{}</STYLE><script>var a=1;</script></head><body><nav>Home | About</nav>"+
				"<main><h1>Title</h1><p>Fish &amp; chips   cost &lt;5&gt;</p></main><footer>(c) site</footer></body></html>")
		case "/plain":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<p>no main here</p><div>a\t\tb</div>")
		case "/app.js":
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprint(w, "function f() { return '<b>'; }")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &ua
}

func TestWebFetchRendered(t *testing.T) {
	asked := fakeRender(t, renderedPage{URL: "https://example.com/after", Title: "Ex", Text: "héllo world",
		Scripts: []string{"https://example.com/a.js", "https://cdn.example/b.js"}, Inline: 3}, nil)
	out, err := ExecuteWebFetch(map[string]any{"url": "https://example.com/", "selector": "#x"})
	if err != nil {
		t.Fatal(err)
	}
	want := "URL: https://example.com/after\nTitle: Ex\nRendered: yes\n" +
		"Scripts: 2 from URLs, 3 inline\n  https://example.com/a.js\n  https://cdn.example/b.js\n" +
		"Text: characters 0-11 of 11\n\nhéllo world"
	if out != want {
		t.Errorf("got\n%s\nwant\n%s", out, want)
	}
	if len(*asked) != 1 || (*asked)[0] != "https://example.com/|#x" {
		t.Errorf("renderer asked %v", *asked)
	}
}

func TestWebFetchPages(t *testing.T) {
	fakeRender(t, renderedPage{URL: "https://example.com/", Text: "ábcdefghij"}, nil)
	out, _ := ExecuteWebFetch(map[string]any{"url": "https://example.com/", "offset": float64(3), "max_chars": float64(4)})
	head, body, _ := strings.Cut(out, "\n\n")
	if body != "defg" || !strings.HasSuffix(head, "Text: characters 3-7 of 10; continue with offset=7") {
		t.Errorf("a middle window: %q", out)
	}
	out, _ = ExecuteWebFetch(map[string]any{"url": "https://example.com/", "offset": float64(8), "max_chars": float64(4)})
	if _, body, _ := strings.Cut(out, "\n\n"); body != "ij" || strings.Contains(out, "continue") {
		t.Errorf("the last window: %q", out)
	}
	out, _ = ExecuteWebFetch(map[string]any{"url": "https://example.com/", "offset": float64(99)})
	if !strings.Contains(out, "Text: characters 10-10 of 10\n\n") {
		t.Errorf("past the end: %q", out)
	}
}

func TestWebFetchDefaultWindow(t *testing.T) {
	fakeRender(t, renderedPage{URL: "https://example.com/", Text: strings.Repeat("x", 250000)}, nil)
	out, _ := ExecuteWebFetch(map[string]any{"url": "https://example.com/"})
	if _, body, _ := strings.Cut(out, "\n\n"); len(body) != defaultFetchChars {
		t.Errorf("default window %d chars", len(body))
	}
	out, _ = ExecuteWebFetch(map[string]any{"url": "https://example.com/", "max_chars": float64(10 * maxFetchChars)})
	if _, body, _ := strings.Cut(out, "\n\n"); len(body) != maxFetchChars {
		t.Errorf("max_chars past the cap gave %d chars", len(body))
	}
}

func TestWebFetchFallsBackWithoutBrowser(t *testing.T) {
	srv, ua := pageServer(t)
	fakeRender(t, renderedPage{}, errNoBrowser)
	out, err := ExecuteWebFetch(map[string]any{"url": srv.URL + "/page"})
	if err != nil {
		t.Fatal(err)
	}
	want := "URL: " + srv.URL + "/page\nRendered: no (no browser found); the text is the HTML with tags stripped\n" +
		"Text: characters 0-27 of 27\n\nTitle\nFish & chips cost <5>"
	if out != want {
		t.Errorf("got\n%q\nwant\n%q", out, want)
	}
	if *ua != webUserAgent {
		t.Errorf("User-Agent %q", *ua)
	}
	out, _ = ExecuteWebFetch(map[string]any{"url": srv.URL + "/plain"})
	if !strings.HasSuffix(out, "\n\nno main here\na b") {
		t.Errorf("a page with no main: %q", out)
	}
	out, _ = ExecuteWebFetch(map[string]any{"url": srv.URL + "/app.js"})
	if !strings.HasSuffix(out, "\n\nfunction f() { return '<b>'; }") {
		t.Errorf("a script through the fallback lost its text: %q", out)
	}
}

func TestWebFetchFallsBackWhenTheBrowserFails(t *testing.T) {
	srv, _ := pageServer(t)
	fakeRender(t, renderedPage{}, errors.New("the browser failed: boom"))
	out, err := ExecuteWebFetch(map[string]any{"url": srv.URL + "/page"})
	if err != nil || !strings.Contains(out, "Rendered: no (the browser failed: boom)") || !strings.HasSuffix(out, "Fish & chips cost <5>") {
		t.Errorf("%q, %v", out, err)
	}
}

func TestWebFetchRaw(t *testing.T) {
	srv, _ := pageServer(t)
	asked := fakeRender(t, renderedPage{}, nil)
	out, err := ExecuteWebFetch(map[string]any{"url": srv.URL + "/app.js", "raw": true})
	if err != nil {
		t.Fatal(err)
	}
	want := "URL: " + srv.URL + "/app.js\nRaw: the body as served (text/javascript)\nText: characters 0-30 of 30\n\n" +
		"function f() { return '<b>'; }"
	if out != want {
		t.Errorf("got\n%q\nwant\n%q", out, want)
	}
	out, _ = ExecuteWebFetch(map[string]any{"url": srv.URL + "/page", "raw": true})
	if !strings.Contains(out, "<script>var a=1;</script>") || !strings.Contains(out, "(text/html)") {
		t.Errorf("raw HTML was not as served: %q", out)
	}
	if len(*asked) != 0 {
		t.Errorf("raw rendered: %v", *asked)
	}
}

func TestWebFetchSelectorMissing(t *testing.T) {
	srv, _ := pageServer(t)
	fakeRender(t, renderedPage{}, fmt.Errorf("web_fetch: %w: %q", errSelector, "#x"))
	_, err := ExecuteWebFetch(map[string]any{"url": srv.URL + "/page", "selector": "#x"})
	if err == nil || !strings.Contains(err.Error(), "selector matched nothing") {
		t.Errorf("a missing selector fell back or passed: %v", err)
	}
}

func TestWebFetchRefuses(t *testing.T) {
	srv, _ := pageServer(t)
	fakeRender(t, renderedPage{}, errNoBrowser)
	for _, in := range []map[string]any{
		{},
		{"url": "file:///etc/passwd"},
		{"url": "javascript:alert(1)"},
		{"url": "ftp://example.com/"},
		{"url": "https://"},
	} {
		if _, err := ExecuteWebFetch(in); err == nil || !strings.HasPrefix(err.Error(), "web_fetch") {
			t.Errorf("%v: %v", in, err)
		}
	}
	if _, err := ExecuteWebFetch(map[string]any{"url": srv.URL + "/missing"}); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("404: %v", err)
	}
}

func TestScriptsLineCaps(t *testing.T) {
	var srcs []string
	for i := range maxListedScripts + 5 {
		srcs = append(srcs, fmt.Sprintf("https://x/%d.js", i))
	}
	l := scriptsLine(srcs, 0)
	if !strings.HasPrefix(l, "Scripts: 25 from URLs, 0 inline\n") || !strings.HasSuffix(l, "\n  ... and 5 more") ||
		strings.Count(l, "\n  https://") != maxListedScripts {
		t.Errorf("%s", l)
	}
	if scriptsLine(nil, 0) != "" {
		t.Error("a page with no scripts has a scripts line")
	}
}

func TestFindBrowser(t *testing.T) {
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }
	var looked []string
	look := func(on map[string]bool) func(string) (string, error) {
		return func(n string) (string, error) {
			looked = append(looked, n)
			if on[n] {
				return "/bin/" + n, nil
			}
			return "", exec.ErrNotFound
		}
	}
	if p, ok := findBrowser(getenv, look(map[string]bool{"google-chrome": true, "chromium-browser": true})); !ok || p != "/bin/chromium-browser" {
		t.Errorf("PATH order: %q %v", p, ok)
	}
	if _, ok := findBrowser(getenv, look(nil)); ok {
		t.Error("found a browser on an empty PATH")
	}
	// On Windows, by their folders: Chrome where there is one, else Edge.
	env["ProgramFiles"], env["ProgramFiles(x86)"] = `C:\Program Files`, `C:\Program Files (x86)`
	edge, chrome := `C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`, `C:\Program Files\Google\Chrome\Application\chrome.exe`
	if p, ok := findBrowser(getenv, look(map[string]bool{edge: true})); !ok || p != "/bin/"+edge {
		t.Errorf("Edge: %q %v", p, ok)
	}
	if p, ok := findBrowser(getenv, look(map[string]bool{edge: true, chrome: true})); !ok || p != "/bin/"+chrome {
		t.Errorf("Chrome and Edge: %q %v", p, ok)
	}
	env["GORDI_BROWSER"] = "/opt/chrome"
	looked = nil
	if p, ok := findBrowser(getenv, look(map[string]bool{"chromium": true})); !ok || p != "/opt/chrome" || len(looked) != 0 {
		t.Errorf("GORDI_BROWSER: %q %v, looked %v", p, ok, looked)
	}
	env["GORDI_BROWSER"] = "off"
	if _, ok := findBrowser(getenv, look(map[string]bool{"chromium": true})); ok {
		t.Error("GORDI_BROWSER=off still found one")
	}
}

func TestNetGuard(t *testing.T) {
	g := newNetGuard("localhost")
	resolved := map[string][]net.IP{
		"example.com":   {net.ParseIP("93.184.215.14")},
		"sneaky.test":   {net.ParseIP("93.184.215.14"), net.ParseIP("192.168.1.10")},
		"rebind.test":   {net.ParseIP("127.0.0.1")},
		"v6local.test":  {net.ParseIP("fd00::1")},
		"carrier.test":  {net.ParseIP("100.64.0.9")},
		"localhost":     {net.ParseIP("127.0.0.1")},
		"public6.test":  {net.ParseIP("2606:2800:220:1::1")},
		"linklocal.tst": {net.ParseIP("169.254.169.254")},
	}
	var lookups int
	g.lookup = func(_ context.Context, host string) ([]net.IP, error) {
		lookups++
		if ips, ok := resolved[host]; ok {
			return ips, nil
		}
		return nil, errors.New("no such host")
	}
	ctx := context.Background()
	for raw, want := range map[string]bool{
		"https://example.com/x.js":         true,
		"https://public6.test/":            true,
		"http://localhost:8080/own.css":    true, // the host the fetch named
		"data:text/plain,hi":               true,
		"blob:https://example.com/uuid":    true,
		"https://sneaky.test/":             false, // one private address is enough
		"https://rebind.test/":             false,
		"http://v6local.test/":             false,
		"http://carrier.test/":             false,
		"http://linklocal.tst/latest/meta": false,
		"http://127.0.0.1:3001/":           false,
		"http://[::1]/":                    false,
		"http://10.0.0.5/":                 false,
		"http://169.254.169.254/":          false,
		"https://unresolvable.test/":       false,
		"file:///etc/passwd":               false,
		"chrome://settings":                false,
	} {
		if got := g.allow(ctx, raw); got != want {
			t.Errorf("%s: allow %v, want %v", raw, got, want)
		}
	}
	n := lookups
	g.allow(ctx, "https://example.com/other.js")
	if lookups != n {
		t.Error("a host was resolved twice in one fetch")
	}
}

func TestExtractJSQuotesTheSelector(t *testing.T) {
	js := extractJS(`a[title="x"]'); alert(1); ('`)
	if !strings.Contains(js, `const sel = "a[title=\"x\"]'); alert(1); ('";`) {
		t.Errorf("the selector is not a JSON string literal:\n%s", js)
	}
	if !strings.Contains(extractJS(""), `const sel = "";`) {
		t.Error("no selector")
	}
}

// TestBrowserRender runs a real browser when one is found: a page served from localhost renders text its
// script writes, lists its scripts, and its script's request to another loopback host (127.0.0.1) is
// refused by the guard.
func TestBrowserRender(t *testing.T) {
	if _, ok := findBrowser(os.Getenv, exec.LookPath); !ok {
		t.Skip("no browser")
	}
	secret := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		fmt.Fprint(w, "SECRET")
	}))
	defer secret.Close()
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app.js":
			w.Header().Set("Content-Type", "text/javascript")
			fmt.Fprintf(w, `document.getElementById('out').textContent = 'built by script, long enough to be the main region of this page '.repeat(4);
fetch(%q).then(r => r.text()).then(t => { document.getElementById('leak').textContent = 'LEAK ' + t; })
  .catch(() => { document.getElementById('leak').textContent = 'blocked'; });`, secret.URL+"/")
		default:
			fmt.Fprint(w, `<html><head><title>T</title></head><body><nav>menu</nav><main><p id="out"></p><p id="leak">pending</p></main>`+
				`<script src="/app.js"></script><script>var inline = 1;</script></body></html>`)
		}
	}))
	defer page.Close()
	temp, err := os.MkdirTemp("", "gordi") // t.TempDir's is long, for the browser's socket
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(temp)
	for _, name := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(name, temp)
	}
	raw := strings.Replace(page.URL, "127.0.0.1", "localhost", 1) + "/"
	ctx, cancel := context.WithTimeout(context.Background(), renderTimeout)
	defer cancel()
	p, err := browserRender(ctx, raw, "")
	if err != nil {
		t.Fatal(err)
	}
	if p.Title != "T" || !strings.Contains(p.Text, "built by script") || strings.Contains(p.Text, "menu") {
		t.Errorf("rendered %+v", p)
	}
	if strings.Contains(p.Text, "LEAK") || strings.Contains(p.Text, "SECRET") {
		t.Errorf("the page's script read another loopback host:\n%s", p.Text)
	}
	if !strings.Contains(p.Text, "blocked") {
		t.Errorf("the request to %s neither failed nor finished in time:\n%s", secret.URL, p.Text)
	}
	if len(p.Scripts) != 1 || !strings.HasSuffix(p.Scripts[0], "/app.js") || p.Inline != 1 {
		t.Errorf("scripts %v, inline %d", p.Scripts, p.Inline)
	}
	start := time.Now()
	if _, err := browserRender(ctx, raw, "#nope"); !errors.Is(err, errSelector) {
		t.Errorf("a missing selector: %v", err)
	}
	if left, err := os.ReadDir(temp); err != nil || len(left) != 0 {
		t.Errorf("left behind: %v, %v", left, err)
	}
	t.Logf("second render %.1fs", time.Since(start).Seconds())
}
