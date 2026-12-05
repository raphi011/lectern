package epub_test

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/raphi011/lectern/internal/epub"
)

func TestWriterOutputIsValidXML(t *testing.T) {
	var buf bytes.Buffer
	w, err := epub.New(&buf, epub.Book{ID: "x", Title: "Bad\x01 title & co", Modified: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Chapter("Chapter\x0c one", []byte("<p>form\x0cfeed, esc\x1b and \xff bad UTF-8</p>")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if f := zr.File[0]; f.Name != "mimetype" || f.Method != zip.Store || f.Flags != 0 {
		t.Errorf("first entry %q, method %d, flags %d; want mimetype, stored, no data descriptor", f.Name, f.Method, f.Flags)
	}
	for _, f := range zr.File {
		if !strings.HasSuffix(f.Name, ".xhtml") && !strings.HasSuffix(f.Name, ".opf") {
			continue
		}
		r, _ := f.Open()
		raw, _ := io.ReadAll(r)
		d := xml.NewDecoder(bytes.NewReader(raw))
		for {
			if _, err := d.Token(); err != nil {
				if !errors.Is(err, io.EOF) {
					t.Errorf("%s: %v\n%s", f.Name, err, raw)
				}
				break
			}
		}
	}
}
