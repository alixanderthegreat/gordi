package paths

import (
	"net/url"
	"strings"
)

// vendorHosts are the providers' own API hosts, the ones their clients reach by default.
var vendorHosts = map[string]bool{
	"api.openai.com":    true,
	"api.anthropic.com": true,
}

// NamesItselfTo reports whether a request to rawURL carries X-Client: gordi. It does for a
// server the user configured, which may log or route by client; it doesn't for a provider's own
// API host, or a URL that doesn't parse.
func NamesItselfTo(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return false
	}
	return !vendorHosts[strings.ToLower(u.Hostname())]
}
