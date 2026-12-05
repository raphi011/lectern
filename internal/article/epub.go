package article

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"iter"
	"path"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	goldhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"

	"github.com/raphi011/lectern/internal/epub"
	"github.com/raphi011/lectern/internal/store"
)

// xhtml renders article markdown as XHTML. Raw HTML is dropped and
// dangerous link targets blanked, as in the reader.
var xhtml = goldmark.New(
	goldmark.WithExtensions(extension.Table, extension.Strikethrough),
	goldmark.WithRendererOptions(goldhtml.WithXHTML()),
)

// UnreadText returns the user's unread articles that have text, newest
// first, as the library lists them.
func UnreadText(ctx context.Context, sc store.Scoped) iter.Seq2[Article, error] {
	return func(yield func(Article, error) bool) {
		after := ""
		for {
			page, next, err := List(ctx, sc, Unread, "", after)
			if err != nil {
				yield(Article{}, err)
				return
			}
			for _, row := range page {
				if row.FetchStatus != Done {
					continue
				}
				a, err := Get(ctx, sc, row.ID)
				if errors.Is(err, ErrNotFound) {
					continue // deleted meanwhile
				}
				if !yield(a, err) || err != nil {
					return
				}
			}
			if next == "" {
				return
			}
			after = next
		}
	}
}

// WriteEPUB writes articles to w as one book, a chapter each, with the
// stored images they show. Articles without text are left out.
func (s *Service) WriteEPUB(ctx context.Context, sc store.Scoped, w io.Writer, b epub.Book, articles iter.Seq2[Article, error]) error {
	book, err := epub.New(w, b)
	if err != nil {
		return fmt.Errorf("article: epub: %w", err)
	}
	for a, err := range articles {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if a.FetchStatus != Done {
			continue
		}
		if err := s.chapter(sc, book, a); err != nil {
			return fmt.Errorf("article: epub %s: %w", a.ID, err)
		}
	}
	return book.Close()
}

// epubImages are the stored image types EPUB readers must support; others
// would need a fallback, so they are left out.
var epubImages = map[string]bool{".jpg": true, ".png": true, ".gif": true, ".webp": true, ".svg": true}

// chapter adds one article to book: a heading, a byline linking the
// original, and its text with stored images packed alongside.
func (s *Service) chapter(sc store.Scoped, book *epub.Writer, a Article) error {
	src := []byte(a.Markdown)
	doc := xhtml.Parser().Parse(text.NewReader(src))
	var images []*ast.Image
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if img, ok := n.(*ast.Image); ok && entering {
			images = append(images, img)
		}
		return ast.WalkContinue, nil
	})
	for _, img := range images {
		name, local := strings.CutPrefix(string(img.Destination), ImagePath)
		if !local || !epubImages[path.Ext(name)] {
			unwrap(img) // a reader can't fetch it: keep the alt text
			continue
		}
		file := "images/" + name
		if !book.HasFile(file) {
			f, ctype, err := s.OpenImage(sc, name)
			if errors.Is(err, ErrNoImage) {
				unwrap(img)
				continue
			}
			if err != nil {
				return err
			}
			err = book.File(file, ctype, f)
			_ = f.Close()
			if err != nil {
				return err
			}
		}
		img.Destination = []byte(file)
	}

	var body bytes.Buffer
	fmt.Fprintf(&body, "<h1>%s</h1>\n", html.EscapeString(a.Title))
	byline := []string{fmt.Sprintf(`<a href="%s">%s</a>`, html.EscapeString(a.URL), html.EscapeString(a.Site))}
	if a.Author != "" {
		byline = append(byline, html.EscapeString(a.Author))
	}
	if a.PublishedAt != nil {
		byline = append(byline, a.PublishedAt.Format("2006-01-02"))
	}
	fmt.Fprintf(&body, "<p class=\"byline\">%s</p>\n", strings.Join(byline, " · "))
	if err := xhtml.Renderer().Render(&body, src, doc); err != nil {
		return err
	}
	return book.Chapter(a.Title, body.Bytes())
}

// unwrap replaces an image with its alt text.
func unwrap(img *ast.Image) {
	parent := img.Parent()
	for c := img.FirstChild(); c != nil; {
		next := c.NextSibling()
		img.RemoveChild(img, c)
		parent.InsertBefore(parent, img, c)
		c = next
	}
	parent.RemoveChild(parent, img)
}
