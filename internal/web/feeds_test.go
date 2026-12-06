package web

import (
	"bytes"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/raphi011/lectern/internal/article"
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
<entry><title>Slow bread</title><summary>Rises overnight.</summary><link href="`+site.URL+`/bread"/></entry>
<entry><title>Quick rolls</title><link href="`+site.URL+`/rolls"/></entry></feed>`)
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
		saves := regexp.MustCompile(`action="(/articles/[0-9a-f-]{36})/save"`).FindAllStringSubmatch(body, -1)
		if !strings.Contains(body, "Bread blog") || !strings.Contains(body, "Slow bread") || !strings.Contains(body, "2 left") || len(saves) != 2 {
			t.Fatalf("feed page:\n%s", body)
		}
		// Entries show the feed's summary, under a heading per date.
		if !strings.Contains(body, "Rises overnight.") || !strings.Contains(body, `class="entry-day__label">Today</h2>`) {
			t.Errorf("feed page lacks the summary or the date heading:\n%s", body)
		}
		// Unfollow sits inside the settings form, so it must not be a form.
		if !strings.Contains(body, `formaction="`+loc+`/delete"`) {
			t.Error("unfollow button does not post to delete")
		}
		// Entries list newest first: the feed gives no dates, so in its order.
		entry, rolls := saves[0][1]+"/save", saves[1][1]
		if _, _, body := b.get("/feeds"); !strings.Contains(body, "Quick rolls") || !strings.Contains(body, "All feeds") {
			t.Errorf("all feeds page:\n%s", body)
		}

		// Saving an entry fetches it, opens it to read and takes it off the
		// list of open ones.
		if status, read, _ := b.post(entry, nil); status != http.StatusSeeOther || read != strings.TrimSuffix(entry, "/save") {
			t.Fatalf("save entry = %d %q", status, read)
		} else if _, _, body := b.open(read); !strings.Contains(body, "Slow bread") {
			t.Errorf("saved entry does not open in the reader:\n%s", body)
		}
		if _, _, body := b.get(loc); strings.Contains(body, "Slow bread") || !strings.Contains(body, "1 left") {
			t.Errorf("saved entry still open:\n%s", body)
		}
		if _, _, body := b.get(loc + "?all=1"); !strings.Contains(body, "In library") {
			t.Error("saved entry not marked in the full list")
		}
		if _, _, body := b.get("/library"); !strings.Contains(body, "Slow bread") {
			t.Error("saved entry not in the library")
		}

		// Archiving one: off the list, in the full list to bring back, not
		// in the library's archive.
		if status, _, _ := b.post(rolls+"/archive", url.Values{"on": {"1"}, "next": {loc}}); status != http.StatusSeeOther {
			t.Fatalf("archive entry = %d", status)
		}
		if _, _, body := b.get(loc); strings.Contains(body, "Quick rolls") || !strings.Contains(body, "up to date") {
			t.Errorf("archived entry still open:\n%s", body)
		}
		if _, _, body := b.get(loc + "?all=1"); !strings.Contains(body, "Quick rolls") || !strings.Contains(body, `action="`+rolls+`/archive"`) {
			t.Error("archived entry not in the full list")
		}
		if _, _, body := b.get("/library?view=archive"); strings.Contains(body, "Quick rolls") {
			t.Error("archived feed entry in the library")
		}
		if status, _, _ := b.post(rolls+"/archive", url.Values{"on": {"0"}, "next": {loc}}); status != http.StatusSeeOther {
			t.Fatalf("unarchive entry = %d", status)
		}

		// Archive all takes only what the page showed.
		_, _, body = b.get("/feeds")
		before := regexp.MustCompile(`name="before" value="([^"]+)"`).FindStringSubmatch(body)
		if before == nil || !strings.Contains(body, "Archive all 1") {
			t.Fatalf("no archive all:\n%s", body)
		}
		if status, _, _ := b.post("/feeds/archive", url.Values{"before": {"2000-01-01T00:00:00Z"}, "next": {"/feeds"}}); status != http.StatusSeeOther {
			t.Fatalf("archive all = %d", status)
		}
		if _, _, body := b.get("/feeds"); !strings.Contains(body, "Quick rolls") {
			t.Error("archive all took an entry found after the page was made")
		}
		if status, _, _ := b.post("/feeds/archive", url.Values{"before": {"soon"}}); status != http.StatusBadRequest {
			t.Errorf("archive all without a time = %d", status)
		}
		if status, back, _ := b.post(loc+"/archive", url.Values{"before": {before[1]}, "next": {"/feeds"}}); status != http.StatusSeeOther || back != "/feeds" {
			t.Fatalf("archive all of the feed = %d %q", status, back)
		}
		if _, _, body := b.get("/feeds"); strings.Contains(body, "Quick rolls") || !strings.Contains(body, "up to date") {
			t.Errorf("after archive all:\n%s", body)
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
			func() (int, string, string) { return other.post(entry, nil) },
			func() (int, string, string) { return other.post(rolls+"/archive", url.Values{"on": {"1"}}) },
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
		if status, _, body := b.get("/feeds/new", "Accept-Language", "de"); status != http.StatusOK || !strings.Contains(body, ">Folgen<") {
			t.Errorf("German feeds = %d", status)
		}
	})
}

func TestFeedPaging(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		b := newApp(t, db, config.Config{})
		b.setup()
		site := testSite(t)
		const total = article.PageSize + 5
		blog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/atom+xml")
			_, _ = io.WriteString(w, `<feed xmlns="http://www.w3.org/2005/Atom"><title>Busy blog</title>`)
			for i := range total {
				_, _ = fmt.Fprintf(w, `<entry><title>Post %d</title><link href="%s/p%d"/></entry>`, i, site.URL, i)
			}
			_, _ = io.WriteString(w, `</feed>`)
		}))
		t.Cleanup(blog.Close)

		_, loc, _ := b.post("/feeds", url.Values{"url": {blog.URL + "/atom"}})
		entries := regexp.MustCompile(`id="entry-[0-9a-f-]{36}"`)
		older := regexp.MustCompile(`href="([^"]+)">Older entries`)
		_, _, body := b.get(loc)
		next := older.FindStringSubmatch(body)
		if n := len(entries.FindAllString(body, -1)); n != article.PageSize || next == nil {
			t.Fatalf("first page: %d entries, next %q", n, next)
		}
		_, _, body = b.get(html.UnescapeString(next[1]))
		if n := len(entries.FindAllString(body, -1)); n != total-article.PageSize || older.MatchString(body) || !strings.Contains(body, "Post "+strconv.Itoa(total-1)) {
			t.Errorf("second page: %d entries\n%s", n, body)
		}
	})
}

func TestDeleteArticle(t *testing.T) {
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

		// A pasted link goes for good, and only its owner can delete it. Its
		// image goes once no other article shows it.
		_, loc, _ := b.post("/articles", url.Values{"url": {site.URL + "/bread"}})
		_, twin, _ := b.post("/articles", url.Values{"url": {site.URL + "/bread-again"}})
		_, _, body := b.open(loc)
		img := regexp.MustCompile(`src="(/img/[0-9a-f]{64}\.png)"`).FindStringSubmatch(body)
		if img == nil || !strings.Contains(body, "Delete for good") {
			t.Fatalf("reader lacks the image or the delete prompt:\n%s", body)
		}
		other := newUserBrowser(t, b, db, "ben")
		if status, _, _ := other.post(loc+"/delete", nil); status != http.StatusNotFound {
			t.Errorf("delete by another user = %d", status)
		}
		if status, to, _ := b.post(loc+"/delete", nil); status != http.StatusSeeOther || to != "/library" {
			t.Errorf("delete = %d %q", status, to)
		}
		if status, _, _ := b.open(loc); status != http.StatusNotFound {
			t.Errorf("deleted article = %d", status)
		}
		if status, _, _ := b.post(loc+"/delete", nil); status != http.StatusNotFound {
			t.Errorf("second delete = %d", status)
		}
		if status, _, _ := b.get(img[1]); status != http.StatusOK {
			t.Errorf("image another article shows = %d", status)
		}
		b.post(twin+"/delete", nil)
		if status, _, _ := b.get(img[1]); status != http.StatusNotFound {
			t.Errorf("image of deleted articles = %d", status)
		}

		// One from a followed feed stays as an archived entry, or the feed
		// would list it as new again. It keeps the title its page gave it.
		_, feed, _ := b.post("/feeds", url.Values{"url": {blog.URL + "/atom"}})
		_, _, body = b.get(feed)
		entry := regexp.MustCompile(`action="(/articles/[0-9a-f-]{36})/save"`).FindStringSubmatch(body)[1]
		b.post(entry+"/save", nil)
		b.post(entry+"/delete", nil)
		if _, _, body := b.get("/library"); strings.Contains(body, "Slow bread") {
			t.Errorf("library after deleting:\n%s", body)
		}
		if _, _, body := b.get(feed); !strings.Contains(body, "up to date") {
			t.Errorf("deleted entry is open again:\n%s", body)
		}
		if _, _, body := b.get(feed + "?all=1"); !strings.Contains(body, "Slow bread") || strings.Contains(body, "In library") {
			t.Errorf("deleted entry in the full list:\n%s", body)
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
		read := regexp.MustCompile(`href="(/articles/[^"/]+)"`).FindStringSubmatch(body)
		if _, _, body := b.open(read[1]); !strings.Contains(body, `href="/library?tag=Recipes"`) {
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
		_, _, body = b.get(loc + "?all=1")
		if !strings.Contains(body, "Bakery news") || !strings.Contains(body, "every 6 hours") || strings.Count(body, "In library") != 3 {
			t.Errorf("site page:\n%s", body)
		}
		if _, _, body := b.get("/library"); !strings.Contains(body, "Slow bread") {
			t.Error("save every entry did not save the posts")
		}

		// The rule can be edited later, from the site's settings.
		edit := regexp.MustCompile(`href="(/feeds/site\?[^"]+)">Edit rule`).FindStringSubmatch(body)
		if edit == nil {
			t.Fatalf("no edit rule link:\n%s", body)
		}
		_, _, body = b.get(html.UnescapeString(edit[1]))
		if !strings.Contains(body, "Posts found: 3") || !strings.Contains(body, `formaction="`+loc+`/rule"`) || strings.Contains(body, "Follow this site") {
			t.Fatalf("edit rule page:\n%s", body)
		}
		rule := url.Values{"url": {blog.URL + "/"}, "list": {blog.URL + "/"}, "title": {"Bakery news"}, "link_selector": {"h5 a"}}
		if status, _, body := b.post(loc+"/rule", rule); status != http.StatusUnprocessableEntity || !strings.Contains(body, "finds no posts") {
			t.Errorf("rule finding nothing = %d\n%s", status, body)
		}
		other := newUserBrowser(t, b, db, "ben")
		rule.Set("link_selector", "li a")
		if status, _, _ := other.post(loc+"/rule", rule); status != http.StatusNotFound {
			t.Errorf("other user's rule = %d", status)
		}
		for _, id := range []string{strings.TrimPrefix(loc, "/feeds/"), "../account"} {
			if status, _, _ := other.get("/feeds/site?" + url.Values{"feed": {id}, "url": {blog.URL + "/"}}.Encode()); status != http.StatusNotFound {
				t.Errorf("edit rule page for feed %q = %d", id, status)
			}
		}
		if status, back, _ := b.post(loc+"/rule", rule); status != http.StatusSeeOther || back != loc {
			t.Fatalf("save rule = %d %q", status, back)
		}
		if _, _, body := b.get(loc); !strings.Contains(body, "link_selector=li+a") {
			t.Errorf("site page after saving the rule:\n%s", body)
		}
	})
}
