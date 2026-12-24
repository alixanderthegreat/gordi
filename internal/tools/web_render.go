package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// renderTimeout bounds one rendered fetch, browser start to text.
const renderTimeout = 30 * time.Second

// settle is how long the page's text may keep changing after load before it is read anyway.
const settle = 6 * time.Second

// minRegionChars: a main/article region with less text than this is a stub; the body is read instead.
const minRegionChars = 200

var (
	errNoBrowser = errors.New("no browser found")
	errSelector  = errors.New("selector matched nothing")
)

// browserNames are looked up on PATH, in order, when GORDI_BROWSER is not set.
var browserNames = []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable"}

// windowsBrowsers are where Windows has them, under its folders for programs: none of them is on PATH there.
// Edge comes with Windows.
var windowsBrowsers = []string{`Google\Chrome\Application\chrome.exe`, `Chromium\Application\chrome.exe`, `Microsoft\Edge\Application\msedge.exe`}

// findBrowser is the browser to run: GORDI_BROWSER when set ("off" for none), else the first of browserNames on
// PATH, else the first of windowsBrowsers.
func findBrowser(getenv func(string) string, look func(string) (string, error)) (string, bool) {
	switch p := getenv("GORDI_BROWSER"); p {
	case "off":
		return "", false
	case "":
	default:
		return p, true
	}
	for _, n := range browserNames {
		if p, err := look(n); err == nil {
			return p, true
		}
	}
	for _, b := range windowsBrowsers {
		for _, folder := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} { // unset elsewhere
			if dir := getenv(folder); dir != "" {
				if p, err := look(dir + `\` + b); err == nil {
					return p, true
				}
			}
		}
	}
	return "", false
}

// isPrivate says whether ip is on this machine or its networks: loopback, private, link-local, unspecified
// or carrier-grade NAT.
func isPrivate(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
		return true
	}
	cgnat := net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}
	return cgnat.Contains(ip)
}

// netGuard decides which of a page's requests may go out. A rendered page runs a stranger's JavaScript on
// this machine, so its requests may not reach loopback or private addresses, except on the host the
// fetch itself named (a page served from a local dev server loads its own assets).
type netGuard struct {
	origin string                                                   // the requested URL's host
	lookup func(ctx context.Context, host string) ([]net.IP, error) // resolves a host name
	mu     sync.Mutex
	seen   map[string]bool // host -> allowed
}

func newNetGuard(origin string) *netGuard {
	return &netGuard{origin: origin, seen: map[string]bool{}, lookup: func(ctx context.Context, host string) ([]net.IP, error) {
		return net.DefaultResolver.LookupIP(ctx, "ip", host)
	}}
}

// allow says whether a request for raw may go out.
func (g *netGuard) allow(ctx context.Context, raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch u.Scheme {
	case "data", "blob":
		return true
	case "http", "https", "ws", "wss":
	default:
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return false
	}
	if host == strings.ToLower(g.origin) {
		return true
	}
	g.mu.Lock()
	ok, done := g.seen[host]
	g.mu.Unlock()
	if done {
		return ok
	}
	ok = true
	ips := []net.IP{net.ParseIP(host)}
	if ips[0] == nil {
		lctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		var err error
		ips, err = g.lookup(lctx, host)
		cancel()
		if err != nil || len(ips) == 0 {
			ok = false
		}
	}
	for _, ip := range ips {
		if ip == nil || isPrivate(ip) {
			ok = false
		}
	}
	g.mu.Lock()
	g.seen[host] = ok
	g.mu.Unlock()
	return ok
}

// extractJS returns the text of selector (or of main/article/[role=main], else the body), the page's
// script URLs and its count of inline scripts.
func extractJS(selector string) string {
	sel, _ := json.Marshal(selector)
	return fmt.Sprintf(`(() => {
  const sel = %s;
  let el = sel ? document.querySelector(sel) : document.querySelector('main, article, [role=main]');
  if (sel && !el) return {missing: true};
  const body = document.body ? document.body.innerText : '';
  let text = el ? el.innerText : body;
  if (!sel && text.trim().length < %d) text = body;
  const all = Array.from(document.scripts);
  return {text: text, scripts: all.filter(s => s.src).map(s => s.src), inline: all.filter(s => !s.src).length};
})()`, sel, minRegionChars)
}

// browserRender loads raw in a fresh headless browser and reads it. The browser gets a throwaway profile
// (no cookies, no logins), may not download, has its requests checked by a netGuard, and is killed when
// ctx ends or the read is done.
func browserRender(ctx context.Context, raw, selector string) (renderedPage, error) {
	path, ok := findBrowser(os.Getenv, exec.LookPath)
	if !ok {
		return renderedPage{}, errNoBrowser
	}
	u, err := url.Parse(raw)
	if err != nil {
		return renderedPage{}, err
	}
	dir, err := os.MkdirTemp("", "gordi-browser-*")
	if err != nil {
		return renderedPage{}, err
	}
	defer removeProfile(dir)

	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(path),
		chromedp.UserDataDir(dir),
		chromedp.Flag("disable-extensions", true),
		chromedp.Flag("disable-sync", true),
		chromedp.Flag("no-first-run", true),
		// It is stopped soon, in the middle of what it would download for itself and leave in the temporary folder.
		chromedp.Flag("disable-component-update", true),
		chromedp.Env(temporaryFolder(dir)...),
		// chromedp's own two, and Edge signing a new profile in with the user's Windows account.
		chromedp.Flag("disable-features", "Translate,BlinkGenPropertyTrees,msImplicitSignin"),
	)
	actx, cancelAlloc := chromedp.NewExecAllocator(ctx, opts...)
	defer cancelAlloc()
	tctx, cancelTab := chromedp.NewContext(actx)
	defer cancelTab()

	// Start the browser with one call of its own: a start that fails returns its error here, once. (Events
	// would keep the error in its iterator, and the next call would start a second browser.)
	if err := chromedp.Do(tctx); err != nil {
		return renderedPage{}, fmt.Errorf("the browser failed: %v", err)
	}
	guard := newNetGuard(u.Hostname())
	paused := chromedp.Events(tctx, fetch.RequestPaused)
	if _, err := chromedp.Call(tctx, fetch.Enable, fetch.EnableParams{}); err != nil {
		return renderedPage{}, fmt.Errorf("the browser failed: %v", err)
	}
	go func() {
		for ev, err := range paused {
			if err != nil {
				return
			}
			go func(e fetch.EventRequestPaused) {
				if guard.allow(tctx, e.Request.URL) {
					chromedp.Call(tctx, fetch.ContinueRequest, fetch.ContinueRequestParams{RequestID: e.RequestID})
				} else {
					chromedp.Call(tctx, fetch.FailRequest, fetch.FailRequestParams{RequestID: e.RequestID, ErrorReason: network.ErrorReasonBlockedByClient})
				}
			}(ev)
		}
	}()

	fail := func(err error) (renderedPage, error) {
		return renderedPage{}, fmt.Errorf("the browser failed: %v", err)
	}
	if _, err := chromedp.CallBrowser(tctx, browser.SetDownloadBehavior,
		browser.SetDownloadBehaviorParams{Behavior: browser.SetDownloadBehaviorBehaviorDeny}); err != nil {
		return fail(err)
	}
	// The browser's own user agent, without the "Headless" that some sites turn away.
	v, err := chromedp.CallBrowser(tctx, browser.GetVersion, cdp.Empty{})
	if err != nil {
		return fail(err)
	}
	if _, err := chromedp.Call(tctx, emulation.SetUserAgentOverride,
		emulation.SetUserAgentOverrideParams{UserAgent: strings.Replace(v.UserAgent, "HeadlessChrome", "Chrome", 1)}); err != nil {
		return fail(err)
	}
	if err := chromedp.Do(tctx, chromedp.Navigate(raw)); err != nil {
		return fail(err)
	}
	if err := waitForText(tctx); err != nil {
		return fail(err)
	}
	loc, err := chromedp.Run(tctx, chromedp.Location())
	if err != nil {
		return fail(err)
	}
	title, err := chromedp.Run(tctx, chromedp.Title())
	if err != nil {
		return fail(err)
	}
	type extracted struct {
		Missing bool     `json:"missing"`
		Text    string   `json:"text"`
		Scripts []string `json:"scripts"`
		Inline  int      `json:"inline"`
	}
	res, err := chromedp.Run(tctx, chromedp.Evaluate[extracted](extractJS(selector)))
	if err != nil {
		return fail(err)
	}
	if res.Missing {
		return renderedPage{}, fmt.Errorf("web_fetch: %w: %q", errSelector, selector)
	}
	return renderedPage{URL: loc, Title: title, Text: strings.TrimSpace(res.Text), Scripts: res.Scripts, Inline: res.Inline}, nil
}

// temporaryFolder makes dir the browser's temporary folder too, so that what it leaves there goes with the
// profile: killed, it leaves two folders each time. It makes a socket in one of them, and Linux allows a socket's
// path 107 bytes, of which the browser's part takes up to 46: under a longer dir it wouldn't start.
func temporaryFolder(dir string) []string {
	env := []string{"TEMP=" + dir, "TMP=" + dir} // for Windows
	if len(dir) <= 107-46 {
		env = append(env, "TMPDIR="+dir)
	}
	return env
}

// removeProfile removes the browser's folder. Its last processes can hold files there for a moment after it is
// gone, and Windows removes no open file.
func removeProfile(dir string) {
	for range 50 {
		if os.RemoveAll(dir) == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// waitForText waits until the page's text stops changing (two reads 300 ms apart agree), or settle passes.
func waitForText(ctx context.Context) error {
	deadline := time.Now().Add(settle)
	last := -1
	for time.Now().Before(deadline) {
		n, err := chromedp.Run(ctx, chromedp.Evaluate[int](`document.body ? document.body.innerText.length : 0`))
		if err != nil {
			return err
		}
		if n > 0 && n == last {
			return nil
		}
		last = n
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return nil
}
