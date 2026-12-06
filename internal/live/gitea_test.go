package live

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type issue struct {
	Number      int       `json:"number"`
	Title       string    `json:"title"`
	State       string    `json:"state"`
	Updated     time.Time `json:"updated_at"`
	PullRequest *struct{} `json:"pull_request,omitempty"`
	Repository  struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

func mk(repo string, n int, title, state string, day int, pull bool) issue {
	i := issue{Number: n, Title: title, State: state, Updated: time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC)}
	i.Repository.FullName = repo
	if pull {
		i.PullRequest = &struct{}{}
	}
	return i
}

// fakeGitea answers the issue search from a fixed list: an item matches when its title holds q.
func fakeGitea(t *testing.T, items []issue, queries *[]string) *Gitea {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token secret-token" || r.URL.Path != "/api/v1/repos/issues/search" {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		q := r.URL.Query().Get("q")
		*queries = append(*queries, q)
		var out []issue
		for _, it := range items {
			if strings.Contains(strings.ToLower(it.Title), strings.ToLower(q)) {
				out = append(out, it)
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	return &Gitea{URL: srv.URL, Token: "secret-token", HTTP: srv.Client(), Limit: 5}
}

var items = []issue{
	mk("o/census", 955, "drift sees a container's mounted file differ", "open", 4, false),
	mk("o/census", 960, "drift: core container library", "open", 5, false),
	mk("o/gordi", 52, "One box: search by default", "open", 5, true),
}

func TestSearch_wholeQuery(t *testing.T) {
	var qs []string
	g := fakeGitea(t, items, &qs)
	hits, err := g.Search(context.Background(), "  mounted   file ")
	if err != nil || len(hits) != 1 || hits[0].ID != "issue:o/census#955" || hits[0].State != "open" || len(qs) != 1 || qs[0] != "mounted file" {
		t.Fatalf("hits %+v, queries %q, %v", hits, qs, err)
	}
}

// TestSearch_wordsWhenTheWholeFindsNothing: Gitea matches the words together, so a longer query
// falls back to its content words, ranked by how many each matched, then by recency.
func TestSearch_wordsWhenTheWholeFindsNothing(t *testing.T) {
	var qs []string
	g := fakeGitea(t, items, &qs)
	hits, err := g.Search(context.Background(), "is the drift on the library container fixed?")
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, h := range hits {
		ids = append(ids, h.ID)
	}
	if len(ids) < 2 || ids[0] != "issue:o/census#960" || ids[1] != "issue:o/census#955" {
		t.Errorf("hits %v (queries %q); want #960 (library, container, drift) before #955", ids, qs)
	}
	if len(qs) > 4 {
		t.Errorf("%d requests for one search; want at most the whole query and three words", len(qs))
	}
}

func TestSearch_pullsAndLimit(t *testing.T) {
	var qs []string
	g := fakeGitea(t, items, &qs)
	g.Limit = 1
	hits, _ := g.Search(context.Background(), "box")
	if len(hits) != 1 || hits[0].ID != "pull:o/gordi#52" {
		t.Errorf("hits %+v", hits)
	}
}

// TestSearch_refusedSaysSoWithoutTheToken: a refused search is an error that names neither the
// token nor the body.
func TestSearch_refusedSaysSoWithoutTheToken(t *testing.T) {
	var qs []string
	g := fakeGitea(t, items, &qs)
	g.Token = "wrong-token"
	_, err := g.Search(context.Background(), "drift")
	if err == nil || strings.Contains(err.Error(), "wrong-token") || !strings.Contains(err.Error(), "403") {
		t.Errorf("err %v", err)
	}
	var none *Gitea
	if h, err := none.Search(context.Background(), "x"); h != nil || err != nil {
		t.Error("no Gitea, no live hits")
	}
}

func TestGiteaFromTea(t *testing.T) {
	home := t.TempDir()
	p := TeaConfig(home)
	if GiteaFromTea(p) != nil {
		t.Error("no config, no Gitea")
	}
	os.MkdirAll(filepath.Dir(p), 0o700)
	os.WriteFile(p, []byte(`logins:
  - name: other
    url: http://other:3000
    token: other-token
    default: false
  - name: me
    url: http://gitea:3001/
    token: my-token
    default: true
`), 0o600)
	g := GiteaFromTea(p)
	if g == nil || g.URL != "http://gitea:3001" || g.Token != "my-token" || g.Limit != 5 {
		t.Errorf("gitea %+v", g)
	}
	os.WriteFile(p, []byte("logins:\n  - name: x\n    url: http://x\n    token: t\n"), 0o600)
	if GiteaFromTea(p) != nil {
		t.Error("no default login, no Gitea")
	}
}
