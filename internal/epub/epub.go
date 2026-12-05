// Package epub writes EPUB 3 books: chapters of XHTML and the files they
// show, streamed into a zip as they come.
package epub

import (
	"archive/zip"
	"bytes"
	"fmt"
	"hash/crc32"
	"html"
	"io"
	"strings"
	"time"
)

// MediaType is the content type of an EPUB file.
const MediaType = "application/epub+zip"

// Book is what the package document says about a book.
type Book struct {
	// ID identifies the book for readers that keep a library, e.g. a UUID.
	ID       string
	Title    string
	Language string
	Modified time.Time
}

// Writer writes one book. Call Chapter and File in any order, then Close.
type Writer struct {
	zw       *zip.Writer
	book     Book
	chapters []string // titles, in order; chapter n is c<n>.xhtml
	files    []file
	names    map[string]bool
}

type file struct{ name, mediaType string }

// New starts a book on w.
func New(w io.Writer, b Book) (*Writer, error) {
	zw := zip.NewWriter(w)
	// The mimetype entry must come first, stored uncompressed and without a
	// data descriptor, so readers can sniff the format at a fixed offset and
	// streaming unzippers accept it.
	m, err := zw.CreateRaw(&zip.FileHeader{
		Name: "mimetype", Method: zip.Store, CRC32: crc32.ChecksumIEEE([]byte(MediaType)),
		CompressedSize64: uint64(len(MediaType)), UncompressedSize64: uint64(len(MediaType)),
	})
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(m, MediaType); err != nil {
		return nil, err
	}
	wr := &Writer{zw: zw, book: b, names: map[string]bool{}}
	if err := wr.write("META-INF/container.xml", containerXML); err != nil {
		return nil, err
	}
	if err := wr.write("OEBPS/style.css", styleCSS); err != nil {
		return nil, err
	}
	return wr, nil
}

// Chapter adds a chapter. body is well-formed XHTML for inside <body>; it
// may refer to files added with File by their name.
func (w *Writer) Chapter(title string, body []byte) error {
	w.chapters = append(w.chapters, title)
	f, err := w.zw.Create(fmt.Sprintf("OEBPS/c%d.xhtml", len(w.chapters)))
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(f, xhtmlHead, w.lang(), esc(title)); err != nil {
		return err
	}
	if _, err := f.Write(bytes.Map(xmlChar, body)); err != nil {
		return err
	}
	_, err = io.WriteString(f, "\n</body>\n</html>\n")
	return err
}

// HasFile reports whether a file of that name was added.
func (w *Writer) HasFile(name string) bool { return w.names[name] }

// File adds a file chapters refer to, such as an image, under name (a
// path relative to the chapters, like "images/a.png"). Adding a name
// twice is an error.
func (w *Writer) File(name, mediaType string, r io.Reader) error {
	if w.names[name] {
		return fmt.Errorf("epub: %s added twice", name)
	}
	w.names[name] = true
	w.files = append(w.files, file{name, mediaType})
	f, err := w.zw.Create("OEBPS/" + name)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	return err
}

// Close writes the table of contents and package document and finishes the
// zip. It does not close the underlying writer.
func (w *Writer) Close() error {
	if len(w.chapters) == 0 {
		// A book needs one page to be valid.
		if err := w.Chapter(w.book.Title, []byte("<h1>"+esc(w.book.Title)+"</h1>")); err != nil {
			return err
		}
	}
	var nav, manifest, spine strings.Builder
	for i, title := range w.chapters {
		n := i + 1
		fmt.Fprintf(&nav, "<li><a href=\"c%d.xhtml\">%s</a></li>\n", n, esc(title))
		fmt.Fprintf(&manifest, "<item id=\"c%d\" href=\"c%d.xhtml\" media-type=\"application/xhtml+xml\"/>\n", n, n)
		fmt.Fprintf(&spine, "<itemref idref=\"c%d\"/>\n", n)
	}
	for i, f := range w.files {
		fmt.Fprintf(&manifest, "<item id=\"f%d\" href=\"%s\" media-type=\"%s\"/>\n", i+1, esc(f.name), esc(f.mediaType))
	}
	if err := w.write("OEBPS/nav.xhtml", fmt.Sprintf(navXHTML, w.lang(), esc(w.book.Title), nav.String())); err != nil {
		return err
	}
	opf := fmt.Sprintf(packageOPF, esc(w.book.ID), esc(w.book.Title), esc(w.lang()),
		w.book.Modified.UTC().Format(time.RFC3339), manifest.String(), spine.String())
	if err := w.write("OEBPS/content.opf", opf); err != nil {
		return err
	}
	return w.zw.Close()
}

func (w *Writer) lang() string {
	if w.book.Language == "" {
		return "en"
	}
	return w.book.Language
}

func (w *Writer) write(name, content string) error {
	f, err := w.zw.Create(name)
	if err != nil {
		return err
	}
	_, err = io.WriteString(f, content)
	return err
}

// esc escapes text for XML content and attribute values.
func esc(s string) string { return html.EscapeString(strings.Map(xmlChar, s)) }

// xmlChar drops the characters XML 1.0 forbids, such as control
// characters a scraped page may carry, which make readers reject a page.
// Invalid UTF-8 comes out as U+FFFD.
func xmlChar(r rune) rune {
	switch {
	case r == '\t', r == '\n', r == '\r', r >= 0x20 && r <= 0xD7FF, r >= 0xE000 && r <= 0xFFFD, r >= 0x10000 && r <= 0x10FFFF:
		return r
	}
	return -1
}

const containerXML = `<?xml version="1.0" encoding="UTF-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
<rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>
`

const styleCSS = `body { margin: 0 5%; line-height: 1.5; }
h1 { font-size: 1.6em; line-height: 1.25; margin: 1em 0 0.25em; }
.byline { font-size: 0.85em; margin: 0 0 1.5em; }
img { max-width: 100%; height: auto; }
pre { white-space: pre-wrap; font-size: 0.85em; }
blockquote { margin: 1em 0; padding-left: 1em; border-left: 2px solid #999; }
table { border-collapse: collapse; }
td, th { border: 1px solid #999; padding: 0.2em 0.4em; }
`

const xhtmlHead = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" xml:lang="%s">
<head><meta charset="UTF-8"/><title>%s</title><link rel="stylesheet" type="text/css" href="style.css"/></head>
<body>
`

const navXHTML = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE html>
<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops" xml:lang="%s">
<head><meta charset="UTF-8"/><title>%s</title></head>
<body>
<nav epub:type="toc" id="toc"><ol>
%s</ol></nav>
</body>
</html>
`

const packageOPF = `<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="3.0" unique-identifier="id">
<metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
<dc:identifier id="id">%s</dc:identifier>
<dc:title>%s</dc:title>
<dc:language>%s</dc:language>
<meta property="dcterms:modified">%s</meta>
</metadata>
<manifest>
<item id="nav" href="nav.xhtml" media-type="application/xhtml+xml" properties="nav"/>
<item id="css" href="style.css" media-type="text/css"/>
%s</manifest>
<spine>
%s</spine>
</package>
`
