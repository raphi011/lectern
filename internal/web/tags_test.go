package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/raphi011/lectern/internal/config"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/store/storetest"
)

func TestTags(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		b := newApp(t, db, config.Config{})
		b.setup()
		if _, _, body := b.get("/tags"); !strings.Contains(body, "No tags yet") {
			t.Fatalf("empty tags page:\n%s", body)
		}
		csv := "URL,Title,Selection,Folder,Timestamp\nhttps://example.com/a,Alpha,,Unread,1700000000\n"
		if status, _, _ := b.upload("/import/instapaper", "x.csv", csv); status != http.StatusSeeOther {
			t.Fatalf("import = %d", status)
		}
		_, _, body := b.get("/library")
		loc := regexp.MustCompile(`action="(/articles/[0-9a-f-]{36})/star"`).FindStringSubmatch(body)[1]
		if !strings.Contains(body, `href="/tags"`) {
			t.Error("library has no link to tags")
		}

		// Add and remove tags from the reader.
		if status, back, _ := b.post(loc+"/tags", url.Values{"tags": {"Bread, go"}}); status != http.StatusSeeOther || back != loc {
			t.Fatalf("add tags = %d %q", status, back)
		}
		if status, _, body := b.post(loc+"/tags", url.Values{"tags": {strings.Repeat("x", 65)}}); status != http.StatusUnprocessableEntity || !strings.Contains(body, "under 64 characters") {
			t.Errorf("long tag = %d", status)
		}
		if _, _, body := b.post(loc+"/tags/remove", url.Values{"tag": {"GO"}}); body != "" {
			t.Errorf("remove answered %q", body)
		}
		if _, _, body := b.open(loc); !strings.Contains(body, `href="/library?tag=Bread"`) || strings.Contains(body, `tag=go`) || !strings.Contains(body, `action="`+loc+`/tags"`) {
			t.Errorf("reader tags:\n%s", body)
		}

		// Rename, then delete, from the tags page.
		if _, _, body := b.get("/tags"); !strings.Contains(body, `href="/library?tag=Bread"`) || !strings.Contains(body, "1 saved") {
			t.Errorf("tags page:\n%s", body)
		}
		if status, _, body := b.post("/tags/rename", url.Values{"name": {"Bread"}, "to": {"a, b"}}); status != http.StatusUnprocessableEntity || !strings.Contains(body, "without commas") {
			t.Errorf("bad rename = %d", status)
		}
		if status, back, _ := b.post("/tags/rename", url.Values{"name": {"bread"}, "to": {"Baking"}}); status != http.StatusSeeOther || back != "/tags" {
			t.Fatalf("rename = %d %q", status, back)
		}
		if _, _, body := b.get("/library?tag=baking"); !strings.Contains(body, "Alpha") {
			t.Error("renamed tag does not filter")
		}
		if status, _, _ := b.post("/tags/delete", url.Values{"name": {"Baking"}}); status != http.StatusSeeOther {
			t.Fatalf("delete = %d", status)
		}
		if status, _, _ := b.post("/tags/delete", url.Values{"name": {"Baking"}}); status != http.StatusNotFound {
			t.Errorf("delete again = %d", status)
		}
		if _, _, body := b.get("/tags"); !strings.Contains(body, "No tags yet") {
			t.Error("deleted tag still listed")
		}
	})
}
