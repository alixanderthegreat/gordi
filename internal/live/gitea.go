// Package live is search's dynamic side (greatproject #1625): what is true right now, asked at
// search time with a short timeout, next to what the library indexed ahead. Each source is read
// only. The first is Gitea: the issues and pull requests the search names.
package live

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/alixanderthegreat/gordi/internal/recall"
	"gopkg.in/yaml.v3"
)

// Hit is one live thing a search found.
type Hit struct {
	ID      string // "issue:owner/repo#n" or "pull:owner/repo#n"
	Title   string
	State   string // open or closed
	Updated time.Time
	Score   int // how many of the query's words it matched
}

// DefaultTimeout bounds a live search: what isn't back by then isn't shown.
const DefaultTimeout = 2 * time.Second

// Gitea searches a Gitea's issues and pull requests as a user, with their token.
type Gitea struct {
	URL   string
	Token string
	HTTP  *http.Client
	Limit int
}

// TeaConfig is tea's config file under home.
func TeaConfig(home string) string {
	return filepath.Join(home, ".config", "tea", "config.yml")
}

// GiteaFromTea is the Gitea of tea's default login in the config at path, or nil when there's
// none: the search reads Gitea as the person at the keyboard, with no token of its own.
func GiteaFromTea(path string) *Gitea {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var c struct {
		Logins []struct {
			URL     string `yaml:"url"`
			Token   string `yaml:"token"`
			Default bool   `yaml:"default"`
		} `yaml:"logins"`
	}
	if yaml.Unmarshal(raw, &c) != nil {
		return nil
	}
	for _, l := range c.Logins {
		if l.Default && l.URL != "" && l.Token != "" {
			return &Gitea{URL: strings.TrimRight(l.URL, "/"), Token: l.Token, HTTP: &http.Client{}, Limit: 5}
		}
	}
	return nil
}

// Search finds the issues and pull requests that name query: the whole query first, and when
// that finds nothing (Gitea matches the words together) each of its content words, ranked by how
// many each matched, then by how recently it changed. At most Limit.
func (g *Gitea) Search(ctx context.Context, query string) ([]Hit, error) {
	if g == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, DefaultTimeout)
	defer cancel()
	q := strings.Join(strings.Fields(query), " ")
	if q == "" {
		return nil, nil
	}
	hits, err := g.find(ctx, q)
	if err != nil || len(hits) > 0 {
		return g.top(hits), err
	}
	words := recall.ContentWords(q)
	sort.SliceStable(words, func(a, b int) bool { return len(words[a]) > len(words[b]) })
	if len(words) > 3 {
		words = words[:3] // the rarest-looking: longest first
	}
	if len(words) < 2 {
		return nil, nil // one word was the whole query
	}
	byID := map[string]*Hit{}
	for _, w := range words {
		found, err := g.find(ctx, w)
		if err != nil {
			return g.top(collect(byID)), err
		}
		for _, h := range found {
			if have, ok := byID[h.ID]; ok {
				have.Score++
				continue
			}
			h := h
			byID[h.ID] = &h
		}
	}
	return g.top(collect(byID)), nil
}

func collect(byID map[string]*Hit) []Hit {
	out := make([]Hit, 0, len(byID))
	for _, h := range byID {
		out = append(out, *h)
	}
	return out
}

// top is hits best first, at most Limit.
func (g *Gitea) top(hits []Hit) []Hit {
	sort.SliceStable(hits, func(a, b int) bool {
		if hits[a].Score != hits[b].Score {
			return hits[a].Score > hits[b].Score
		}
		return hits[a].Updated.After(hits[b].Updated)
	})
	if g.Limit > 0 && len(hits) > g.Limit {
		hits = hits[:g.Limit]
	}
	return hits
}

// find asks Gitea's issue search for q, issues and pull requests, open or closed.
func (g *Gitea) find(ctx context.Context, q string) ([]Hit, error) {
	u := fmt.Sprintf("%s/api/v1/repos/issues/search?q=%s&state=all&limit=%d", g.URL, url.QueryEscape(q), max(g.Limit, 1))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "token "+g.Token)
	resp, err := g.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("gitea search: %s", resp.Status) // never the token or the body
	}
	var items []struct {
		Number      int       `json:"number"`
		Title       string    `json:"title"`
		State       string    `json:"state"`
		Updated     time.Time `json:"updated_at"`
		PullRequest *struct{} `json:"pull_request"`
		Repository  struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		return nil, err
	}
	out := make([]Hit, 0, len(items))
	for _, it := range items {
		kind := "issue"
		if it.PullRequest != nil {
			kind = "pull"
		}
		out = append(out, Hit{ID: fmt.Sprintf("%s:%s#%d", kind, it.Repository.FullName, it.Number), Title: it.Title, State: it.State, Updated: it.Updated, Score: 1})
	}
	return out, nil
}
