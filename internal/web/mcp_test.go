package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/raphi011/lectern/internal/config"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/store/storetest"
)

// bearerTransport adds a bearer token to every request.
type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// mcpSession connects an MCP client to the app's /mcp with token.
func (b *browser) mcpSession(token string) *mcp.ClientSession {
	b.t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	cs, err := c.Connect(b.t.Context(), &mcp.StreamableClientTransport{
		Endpoint: b.base + mcpPath, HTTPClient: &http.Client{Transport: bearerTransport{token}}, DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		b.t.Fatalf("connect: %v", err)
	}
	b.t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// callTool calls a tool and decodes its structured result into out. It
// fails the test when the tool reports an error unless out is nil; it
// returns the error text.
func callTool(t *testing.T, cs *mcp.ClientSession, name string, args, out any) string {
	t.Helper()
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if res.IsError {
		var msg strings.Builder
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				msg.WriteString(tc.Text)
			}
		}
		if out != nil {
			t.Fatalf("%s failed: %s", name, msg.String())
		}
		return msg.String()
	}
	if out != nil {
		raw, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("%s: decode %s: %v", name, raw, err)
		}
	}
	return ""
}

func TestMCPTools(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		b := newApp(t, db, config.Config{})
		b.setup()
		site := testSite(t)
		blog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/atom+xml")
			_, _ = io.WriteString(w, `<feed xmlns="http://www.w3.org/2005/Atom"><title>Bread blog</title>
<entry><title>Quick rolls</title><link href="`+site.URL+`/rolls"/></entry></feed>`)
		}))
		t.Cleanup(blog.Close)
		cs := b.mcpSession(b.createToken("agent"))

		res, err := cs.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tool := range res.Tools {
			names = append(names, tool.Name)
		}
		slices.Sort(names)
		if want := []string{"add_feed", "get_article", "list_feeds", "reextract_article", "save_url", "search_articles", "tag_article"}; !slices.Equal(names, want) {
			t.Errorf("tools = %v", names)
		}
		if got := cs.InitializeResult().ServerInfo.Name; got != "lectern" {
			t.Errorf("server name %q", got)
		}

		var saved mcpArticle
		callTool(t, cs, "save_url", map[string]any{"url": site.URL + "/bread", "tags": []string{"baking"}}, &saved)
		if saved.Title != "Slow bread" || saved.Status != "done" || saved.SavedAt == nil || saved.Archived {
			t.Fatalf("saved: %+v", saved)
		}
		var failed mcpArticle
		callTool(t, cs, "save_url", map[string]any{"url": site.URL + "/gone"}, &failed)
		if failed.Status != "failed" || failed.Error == "" {
			t.Errorf("failed fetch: %+v", failed)
		}
		if msg := callTool(t, cs, "save_url", map[string]any{"url": "bread"}, nil); !strings.Contains(msg, "- url:") {
			t.Errorf("invalid url: %q", msg)
		}

		var found mcpArticleList
		callTool(t, cs, "search_articles", map[string]any{"query": "FRIDGE"}, &found)
		if len(found.Articles) != 1 || found.Articles[0].ID != saved.ID || found.NextCursor != "" {
			t.Errorf("search: %+v", found)
		}
		callTool(t, cs, "search_articles", map[string]any{"tag": "baking"}, &found)
		if len(found.Articles) != 1 || found.Articles[0].ID != saved.ID {
			t.Errorf("list by tag: %+v", found)
		}
		callTool(t, cs, "search_articles", map[string]any{"view": "starred"}, &found)
		if len(found.Articles) != 0 {
			t.Errorf("starred: %+v", found)
		}

		var tags mcpTags
		callTool(t, cs, "tag_article", map[string]any{"id": saved.ID, "tags": []string{"Bread", "baking"}}, &tags)
		if !slices.Equal(tags.Tags, []string{"baking", "Bread"}) {
			t.Errorf("tags: %v", tags.Tags)
		}
		if msg := callTool(t, cs, "tag_article", map[string]any{"id": saved.ID, "tags": []string{strings.Repeat("x", 65)}}, nil); !strings.Contains(msg, "- tags:") {
			t.Errorf("long tag: %q", msg)
		}

		var again mcpArticle
		callTool(t, cs, "reextract_article", map[string]any{"id": saved.ID}, &again)
		if again.ID != saved.ID || again.Status != "done" {
			t.Errorf("reextract: %+v", again)
		}
		if msg := callTool(t, cs, "reextract_article", map[string]any{"id": failed.ID}, nil); !strings.Contains(msg, "no stored page") {
			t.Errorf("reextract of a failed fetch: %q", msg)
		}

		var text mcpArticleText
		callTool(t, cs, "get_article", map[string]any{"id": saved.ID}, &text)
		if !strings.Contains(text.Markdown, "rises overnight") || len(text.Tags) != 2 || text.URL != site.URL+"/bread" {
			t.Errorf("get: %+v", text)
		}
		if msg := callTool(t, cs, "get_article", map[string]any{"id": "nope"}, nil); !strings.Contains(msg, "not an id") {
			t.Errorf("bad id: %q", msg)
		}
		if msg := callTool(t, cs, "get_article", map[string]any{"id": "0197a3c0-0000-7000-8000-000000000000"}, nil); !strings.Contains(msg, "Not found") {
			t.Errorf("unknown id: %q", msg)
		}

		var f mcpFeed
		callTool(t, cs, "add_feed", map[string]any{"url": blog.URL + "/atom"}, &f)
		if f.Title != "Bread blog" || f.Kind != "feed" || f.Open != 1 {
			t.Errorf("feed: %+v", f)
		}
		if msg := callTool(t, cs, "add_feed", map[string]any{"url": site.URL + "/bread"}, nil); !strings.Contains(msg, "no feed") {
			t.Errorf("page without feed: %q", msg)
		}
		var feeds mcpFeedList
		callTool(t, cs, "list_feeds", map[string]any{}, &feeds)
		if len(feeds.Feeds) != 1 || feeds.Feeds[0].ID != f.ID || feeds.Feeds[0].Open != 1 {
			t.Errorf("feeds: %+v", feeds)
		}

		// Another user's token sees none of it.
		bcs := b.mcpSession(newUserBrowser(t, b, db, "ben").createToken("Ben's agent"))
		if msg := callTool(t, bcs, "get_article", map[string]any{"id": saved.ID}, nil); !strings.Contains(msg, "Not found") {
			t.Errorf("ben reads anna's article: %q", msg)
		}
		if msg := callTool(t, bcs, "tag_article", map[string]any{"id": saved.ID, "tags": []string{"x"}}, nil); !strings.Contains(msg, "Not found") {
			t.Errorf("ben tags anna's article: %q", msg)
		}
		callTool(t, bcs, "search_articles", map[string]any{"query": "fridge"}, &found)
		if len(found.Articles) != 0 {
			t.Errorf("ben finds anna's article: %+v", found)
		}
	})
}

func TestMCPAuth(t *testing.T) {
	b := newApp(t, storetest.SQLite(t), config.Config{})
	b.setup()

	post := func(token string, cookies bool) (int, string) {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, b.base+mcpPath, strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		c := http.DefaultClient
		if cookies {
			c = b.c
		}
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode, res.Header.Get("WWW-Authenticate")
	}
	if status, challenge := post("", false); status != http.StatusUnauthorized || challenge == "" {
		t.Errorf("no token: %d %q", status, challenge)
	}
	if status, _ := post("wrong", false); status != http.StatusUnauthorized {
		t.Errorf("wrong token: %d", status)
	}
	// The session cookie does not open /mcp.
	if status, _ := post("", true); status != http.StatusUnauthorized {
		t.Errorf("cookie: %d", status)
	}
}

func TestSearchPage(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		b := newApp(t, db, config.Config{})
		b.setup()
		site := testSite(t)
		if status, _, _ := b.post("/articles", url.Values{"url": {site.URL + "/bread"}}); status != http.StatusSeeOther {
			t.Fatalf("save = %d", status)
		}
		if status, _, body := b.get("/search"); status != http.StatusOK || !strings.Contains(body, `name="q"`) || strings.Contains(body, "Slow bread") {
			t.Errorf("empty search = %d\n%s", status, body)
		}
		_, _, body := b.get("/search?q=enzymes+flour")
		if !strings.Contains(body, "Slow bread") || !strings.Contains(body, `value="enzymes flour"`) ||
			!strings.Contains(body, `name="next" value="/search?q=enzymes+flour"`) {
			t.Errorf("search:\n%s", body)
		}
		if _, _, body := b.get("/search?q=tomatoes"); !strings.Contains(body, "Nothing found for “tomatoes”.") {
			t.Errorf("no results:\n%s", body)
		}
	})
}
