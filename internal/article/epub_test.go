package article_test

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/epub"
	"github.com/raphi011/lectern/internal/store"
	"github.com/raphi011/lectern/internal/store/storetest"
)

func TestWriteEPUB(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		ctx := t.Context()
		svc, _ := newService(t)
		web := newSite(t)
		sc := db.ScopeFor(storetest.NewUser(t, db, "anna"))

		if _, err := svc.Save(ctx, sc, web.URL+"/one"); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Save(ctx, sc, web.URL+"/two"); err != nil {
			t.Fatal(err)
		}
		web.down.Store(true)
		if _, err := svc.Save(ctx, sc, web.URL+"/failed"); err != nil {
			t.Fatal(err)
		}

		var buf bytes.Buffer
		b := epub.Book{ID: "urn:uuid:test", Title: "Unread & more", Language: "en", Modified: time.Now()}
		if err := svc.WriteEPUB(ctx, sc, &buf, b, article.UnreadText(ctx, sc)); err != nil {
			t.Fatal(err)
		}
		files := readEPUB(t, buf.Bytes())

		if files["OEBPS/c3.xhtml"] != "" {
			t.Error("the failed article is a chapter")
		}
		c1 := files["OEBPS/c1.xhtml"]
		if !strings.Contains(c1, "<h1>On tests</h1>") || !strings.Contains(c1, "watch it fail") {
			t.Errorf("chapter 1 lacks the article:\n%s", c1)
		}
		src := regexp.MustCompile(`<img src="([^"]+)"`).FindAllStringSubmatch(c1+files["OEBPS/c2.xhtml"], -1)
		if len(src) != 2 {
			t.Fatalf("images = %v, want the stored one in each chapter", src)
		}
		for _, m := range src {
			if !strings.HasPrefix(m[1], "images/") || files["OEBPS/"+m[1]] == "" {
				t.Errorf("image %q is not packed", m[1])
			}
		}
		if n := strings.Count(files["OEBPS/content.opf"], `media-type="image/png"`); n != 1 {
			t.Errorf("the shared image is in the manifest %d times", n)
		}
		if !strings.Contains(files["OEBPS/content.opf"], "<dc:title>Unread &amp; more</dc:title>") {
			t.Errorf("package document:\n%s", files["OEBPS/content.opf"])
		}
	})
}

func TestWriteEPUBEmpty(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.DB) {
		svc, _ := newService(t)
		sc := db.ScopeFor(storetest.NewUser(t, db, "anna"))
		var buf bytes.Buffer
		if err := svc.WriteEPUB(t.Context(), sc, &buf, epub.Book{ID: "x", Title: "Nothing"}, article.UnreadText(t.Context(), sc)); err != nil {
			t.Fatal(err)
		}
		if files := readEPUB(t, buf.Bytes()); files["OEBPS/c1.xhtml"] == "" {
			t.Error("an empty book has no page")
		}
	})
}

// readEPUB checks the container rules and that every XML file is well
// formed, and returns the files by name.
func readEPUB(t *testing.T, b []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	if f := zr.File[0]; f.Name != "mimetype" || f.Method != zip.Store {
		t.Fatalf("first entry %q, method %d; want mimetype, stored", f.Name, f.Method)
	}
	files := map[string]string{}
	for _, f := range zr.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(r)
		_ = r.Close()
		files[f.Name] = string(raw)
		if strings.HasSuffix(f.Name, ".xhtml") || strings.HasSuffix(f.Name, ".opf") || strings.HasSuffix(f.Name, ".xml") {
			d := xml.NewDecoder(bytes.NewReader(raw))
			for {
				if _, err := d.Token(); err != nil {
					if !errors.Is(err, io.EOF) {
						t.Errorf("%s is not well formed: %v\n%s", f.Name, err, raw)
					}
					break
				}
			}
		}
	}
	if files["mimetype"] != epub.MediaType {
		t.Errorf("mimetype = %q", files["mimetype"])
	}
	return files
}
