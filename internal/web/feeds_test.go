package web

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/raphi011/lectern/internal/config"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/store/storetest"
)

// upload posts content as the file field of a multipart form.
func (b *browser) upload(path, name, content string) (int, string, string) {
	b.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", name)
	_, _ = io.WriteString(fw, content)
	_ = mw.Close()
	req, _ := http.NewRequestWithContext(b.t.Context(), http.MethodPost, b.base+path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return b.do(req)
}

var feedPath = regexp.MustCompile(`^/feeds/[0-9a-f-]{36}$`)

func TestFeeds(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		b := newApp(t, db, config.Config{})
		b.setup()
		site := testSite(t)

		blog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/atom+xml")
			_, _ = io.WriteString(w, `<feed xmlns="http://www.w3.org/2005/Atom"><title>Bread blog</title>
<entry><title>Slow bread</title><link href="`+site.URL+`/bread"/></entry></feed>`)
		}))
		t.Cleanup(blog.Close)

		if _, _, body := b.get("/feeds"); !strings.Contains(body, "follow any feeds yet") {
			t.Errorf("empty feeds page:\n%s", body)
		}
		if status, loc, _ := b.post("/feeds", url.Values{"url": {site.URL + "/bread"}}); status != http.StatusSeeOther || loc != "/feeds/site?url="+url.QueryEscape(site.URL+"/bread") {
			t.Errorf("page without a feed = %d %q, want the site preview", status, loc)
		}
		status, loc, _ := b.post("/feeds", url.Values{"url": {blog.URL + "/atom"}})
		if status != http.StatusSeeOther || !feedPath.MatchString(loc) {
			t.Fatalf("follow = %d %q", status, loc)
		}
		_, _, body := b.get(loc)
		entry := regexp.MustCompile(`action="(/articles/[0-9a-f-]{36}/save)"`).FindStringSubmatch(body)
		if !strings.Contains(body, "Bread blog") || !strings.Contains(body, "Slow bread") || entry == nil {
			t.Fatalf("feed page:\n%s", body)
		}

		// Saving an entry fetches it and keeps it in the feed, marked.
		if status, back, _ := b.post(entry[1], url.Values{"next": {loc + "#x"}}); status != http.StatusSeeOther || back != loc+"#x" {
			t.Fatalf("save entry = %d %q", status, back)
		}
		if _, _, body := b.get(loc); !strings.Contains(body, "In library") {
			t.Error("saved entry not marked")
		}
		if _, _, body := b.get("/library"); !strings.Contains(body, "Slow bread") {
			t.Error("saved entry not in the library")
		}

		// Settings.
		if status, _, body := b.post(loc, url.Values{"save_all": {"1"}, "tags": {strings.Repeat("x", 70)}}); status != http.StatusUnprocessableEntity || !strings.Contains(body, "under 64") {
			t.Errorf("bad tags = %d", status)
		}
		if status, _, _ := b.post(loc, url.Values{"save_all": {"1"}, "tags": {"baking"}}); status != http.StatusSeeOther {
			t.Errorf("settings = %d", status)
		}
		if _, _, body := b.get(loc); !strings.Contains(body, `value="baking"`) || !strings.Contains(body, "checked") {
			t.Error("settings not shown")
		}

		// OPML out and in.
		status, _, opml := b.get("/feeds/export.opml")
		if status != http.StatusOK || !strings.Contains(opml, blog.URL) || !strings.Contains(b.last.Header.Get("Content-Disposition"), "attachment") {
			t.Fatalf("export = %d\n%s", status, opml)
		}
		if status, _, body := b.upload("/feeds/import", "x.opml", "nope"); status != http.StatusUnprocessableEntity || !strings.Contains(body, "OPML") {
			t.Errorf("bad OPML = %d", status)
		}
		more := strings.Replace(opml, "</body>", `<outline text="Other" xmlUrl="https://other.example.com/feed"/></body>`, 1)
		if status, back, _ := b.upload("/feeds/import", "x.opml", more); status != http.StatusSeeOther || back != "/feeds?imported=1" {
			t.Fatalf("import = %d %q", status, back)
		}
		if _, _, body := b.get("/feeds?imported=1"); !strings.Contains(body, "Feeds added: 1") || !strings.Contains(body, "Waiting for the first check") {
			t.Errorf("after import:\n%s", body)
		}

		// Another user cannot see or change the feed.
		other := newUserBrowser(t, b, db, "ben")
		for _, try := range []func() (int, string, string){
			func() (int, string, string) { return other.get(loc) },
			func() (int, string, string) { return other.post(loc+"/delete", nil) },
			func() (int, string, string) { return other.post(entry[1], nil) },
		} {
			if status, _, _ := try(); status != http.StatusNotFound {
				t.Errorf("other user = %d", status)
			}
		}

		if status, back, _ := b.post(loc+"/delete", nil); status != http.StatusSeeOther || back != "/feeds" {
			t.Errorf("unfollow = %d %q", status, back)
		}
		if _, _, body := b.get("/library"); !strings.Contains(body, "Slow bread") {
			t.Error("unfollowing removed a saved article")
		}
		if status, _, body := b.get("/feeds", "Accept-Language", "de"); status != http.StatusOK || !strings.Contains(body, ">Folgen<") {
			t.Errorf("German feeds = %d", status)
		}
	})
}

func TestImportInstapaper(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		b := newApp(t, db, config.Config{})
		b.setup()
		if _, _, body := b.get("/account"); !strings.Contains(body, `action="/import/instapaper"`) {
			t.Fatal("account page has no import form")
		}
		if status, _, body := b.upload("/import/instapaper", "x.csv", "Name\nx\n"); status != http.StatusUnprocessableEntity || !strings.Contains(body, "CSV file Instapaper exported") {
			t.Errorf("bad CSV = %d", status)
		}
		csv := "URL,Title,Selection,Folder,Timestamp\nhttps://example.com/a,Alpha,,Recipes,1700000000\nhttps://example.com/b,Beta,,Archive,1700000100\n"
		status, back, _ := b.upload("/import/instapaper", "x.csv", csv)
		if status != http.StatusSeeOther || back != "/library?imported=2" {
			t.Fatalf("import = %d %q", status, back)
		}
		_, _, body := b.get(back)
		if !strings.Contains(body, "Links imported: 2") || !strings.Contains(body, "Alpha") || strings.Contains(body, "Beta") || !strings.Contains(body, "Fetching") {
			t.Errorf("library after import:\n%s", body)
		}
		if _, _, body := b.get("/library?view=archive"); !strings.Contains(body, "Beta") {
			t.Error("archived link not archived")
		}
		_, _, body = b.get("/library?tag=recipes")
		if !strings.Contains(body, "Alpha") || !strings.Contains(body, "Tagged recipes") {
			t.Errorf("tag filter:\n%s", body)
		}
		read := regexp.MustCompile(`href="(/articles/[0-9a-f-]{36})"`).FindStringSubmatch(body)
		if _, _, body := b.get(read[1]); !strings.Contains(body, `href="/library?tag=Recipes"`) {
			t.Errorf("reader shows no tag link:\n%s", body)
		}
	})
}

func TestFollowSite(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		b := newApp(t, db, config.Config{})
		b.setup()
		site := testSite(t)
		blog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, `<html><head><title>Bakery news</title></head><body><nav><a href="/a">A</a><a href="/b">B</a><a href="/c">C</a></nav><ul>
<li><a class="post" href="`+site.URL+`/rye">Rye that keeps for a week</a></li>
<li><a class="post" href="`+site.URL+`/spelt">Spelt without the crumble</a></li>
<li><a class="post" href="`+site.URL+`/wheat">Wheat, slowly</a></li></ul></body></html>`)
		}))
		t.Cleanup(blog.Close)

		if status, _, body := b.get("/feeds/site"); status != http.StatusOK || strings.Contains(body, "Follow this site") {
			t.Errorf("empty site page = %d", status)
		}
		// Links to other hosts are not a list of the site's posts.
		_, _, body := b.get("/feeds/site?url=" + url.QueryEscape(blog.URL+"/") + "&detect=1")
		if !strings.Contains(body, "Repeating list of posts: not found") {
			t.Fatalf("detection across hosts:\n%s", body)
		}
		// The user writes the rule.
		q := url.Values{"url": {blog.URL + "/"}, "list": {blog.URL + "/"}, "title": {"Bakery news"}, "link_selector": {"a.post"}}
		_, _, body = b.get("/feeds/site?" + q.Encode())
		if !strings.Contains(body, "Posts found: 3") || !strings.Contains(body, "Spelt without the crumble") {
			t.Fatalf("preview of the rule:\n%s", body)
		}
		q.Set("link_selector", "a[")
		if status, _, body := b.get("/feeds/site?" + q.Encode()); status != http.StatusUnprocessableEntity || !strings.Contains(body, "CSS selector") {
			t.Errorf("bad selector = %d", status)
		}
		q.Set("link_selector", "a.post")
		q.Set("save_all", "1")
		q.Set("tags", "baking")
		status, loc, _ := b.post("/feeds/sites", q)
		if status != http.StatusSeeOther || !feedPath.MatchString(loc) {
			t.Fatalf("follow site = %d %q", status, loc)
		}
		_, _, body = b.get(loc)
		if !strings.Contains(body, "Bakery news") || !strings.Contains(body, "every 6 hours") || strings.Count(body, "In library") != 3 {
			t.Errorf("site page:\n%s", body)
		}
		if _, _, body := b.get("/library"); !strings.Contains(body, "Slow bread") {
			t.Error("save every entry did not save the posts")
		}
	})
}
