package web

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/raphi011/lectern/internal/config"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/store/storetest"
)

const sentPage = `<html><head><title>Behind a wall</title></head><body><article><h1>Behind a wall</h1>
<p>This site answers lectern with an error page, so the reader sends the page from its own browser, which the site lets through.</p>
<p>What arrives is the page as the browser shows it, scripts already run, and lectern extracts it like any page it fetched itself.</p>
</article></body></html>`

// api sends a REST API request with token as the Bearer credential; ""
// sends none. It uses no cookies.
func (b *browser) api(path, token, body string) (int, map[string]any) {
	b.t.Helper()
	req, _ := http.NewRequestWithContext(b.t.Context(), http.MethodPost, b.base+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(res.Body)
	b.last = res
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		b.t.Fatalf("%s: %d, not JSON: %s", path, res.StatusCode, raw)
	}
	return res.StatusCode, v
}

func TestCapturePage(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		b := newApp(t, db, config.Config{})
		b.setup()
		site := testSite(t)

		// A share puts the link in text; the page offers to save it.
		status, _, body := b.get("/save?" + url.Values{"title": {"Bread"}, "text": {"Look: " + site.URL + "/bread"}}.Encode())
		if status != http.StatusOK || !strings.Contains(body, `value="`+site.URL+`/bread"`) {
			t.Fatalf("share = %d\n%s", status, body)
		}
		status, loc, _ := b.post("/save", url.Values{"url": {site.URL + "/bread"}, "html": {""}})
		if status != http.StatusSeeOther || !articlePath.MatchString(loc) {
			t.Fatalf("save shared link = %d %q", status, loc)
		}

		// The bookmarklet sends the page for a link lectern cannot fetch.
		var form bytes.Buffer
		mw := multipart.NewWriter(&form)
		_ = mw.WriteField("url", site.URL+"/gone")
		_ = mw.WriteField("html", sentPage)
		_ = mw.Close()
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, b.base+"/save", &form)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		status, loc, _ = b.do(req)
		if status != http.StatusSeeOther || !articlePath.MatchString(loc) {
			t.Fatalf("save sent page = %d %q", status, loc)
		}
		if _, _, body := b.open(loc); !strings.Contains(body, "Behind a wall") || !strings.Contains(body, "its own browser") {
			t.Fatalf("reader:\n%s", body)
		}

		if status, _, body := b.post("/save", url.Values{"url": {"nope"}}); status != http.StatusUnprocessableEntity || !strings.Contains(body, "Enter a full link") {
			t.Errorf("invalid link = %d\n%s", status, body)
		}
		// Another site cannot post to the save page with the user's cookie.
		if status, _, _ := b.post("/save", url.Values{"url": {site.URL + "/x"}, "html": {sentPage}}, "Sec-Fetch-Site", "cross-site"); status != http.StatusForbidden {
			t.Errorf("cross-site save = %d, want 403", status)
		}

		// The account page offers the bookmarklet for this instance.
		if _, _, body := b.get("/account"); !strings.Contains(body, `href="javascript:(()=&gt;{const o=&#34;`+b.base+`&#34;`) {
			t.Errorf("account page has no bookmarklet:\n%s", body)
		}
	})
}

func TestManifest(t *testing.T) {
	b := newApp(t, storetest.SQLite(t), config.Config{})
	b.setup()
	b.c.Jar = nil
	status, _, body := b.get("/manifest.webmanifest")
	var m struct {
		ShareTarget struct {
			Action string            `json:"action"`
			Method string            `json:"method"`
			Params map[string]string `json:"params"`
		} `json:"share_target"`
	}
	if status != http.StatusOK || json.Unmarshal([]byte(body), &m) != nil || m.ShareTarget.Action != "/save" || m.ShareTarget.Method != "GET" || m.ShareTarget.Params["url"] != "url" {
		t.Fatalf("manifest = %d\n%s", status, body)
	}
}

func TestAPISaveArticle(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		b := newApp(t, db, config.Config{})
		b.setup()
		site := testSite(t)
		token := b.createToken("script")

		if status, v := b.api("/api/articles", "", `{"url":"`+site.URL+`/bread"}`); status != http.StatusUnauthorized || b.last.Header.Get("WWW-Authenticate") == "" || v["error"] == nil {
			t.Fatalf("no token = %d %v", status, v)
		}
		if status, _ := b.api("/api/articles", "wrong", `{"url":"`+site.URL+`/bread"}`); status != http.StatusUnauthorized {
			t.Fatalf("wrong token = %d", status)
		}
		if status, _ := b.api("/api/articles", token, `{"url":`); status != http.StatusBadRequest {
			t.Errorf("bad JSON = %d", status)
		}
		if status, v := b.api("/api/articles", token, `{"url":"bread"}`); status != http.StatusUnprocessableEntity || v["errors"].(map[string]any)["url"] == nil {
			t.Errorf("invalid link = %d %v", status, v)
		}

		status, v := b.api("/api/articles", token, `{"url":"`+site.URL+`/bread"}`)
		if status != http.StatusOK || v["title"] != "Slow bread" || v["status"] != "done" || v["id"] == "" {
			t.Fatalf("save = %d %v", status, v)
		}
		html, _ := json.Marshal(sentPage)
		status, v = b.api("/api/articles", token, `{"url":"`+site.URL+`/gone","html":`+string(html)+`}`)
		if status != http.StatusOK || v["title"] != "Behind a wall" || v["status"] != "done" {
			t.Fatalf("save with page = %d %v", status, v)
		}
		// A failed fetch is a saved article, not an error.
		status, v = b.api("/api/articles", token, `{"url":"`+site.URL+`/gone"}`)
		if status != http.StatusOK || v["status"] != "done" {
			t.Errorf("saving again keeps the sent page = %d %v", status, v)
		}

		// Tokens open the API only, not the app.
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, b.base+"/library", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := (&http.Client{CheckRedirect: b.c.CheckRedirect}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusFound {
			t.Errorf("library with a token = %d, want a redirect to sign in", res.StatusCode)
		}
	})
}
