package ui

import (
	"context"
	"io"

	"github.com/a-h/templ"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
)

// LibraryView is the library page: the save form and one list.
type LibraryView struct {
	Form Form
	// View is the list shown: "unread", "starred" or "archive".
	View     string
	Articles []ArticleRow
	// Next is the link to the following page, or "".
	Next string
}

// ArticleRow is one article in a list.
type ArticleRow struct {
	ID      string
	Title   string
	Site    string
	Minutes int
	// Saved is the already-formatted date it was saved.
	Saved    string
	Starred  bool
	Archived bool
	// Failed means fetching it did not work; it has no text yet.
	Failed bool
}

// ReaderView is one article.
type ReaderView struct {
	ID      string
	URL     string
	Title   string
	Site    string
	Author  string
	Minutes int
	// Published and Saved are already formatted; Published may be "".
	Published string
	Saved     string
	Markdown  string
	Starred   bool
	Archived  bool
	// Problem is the translated reason the article has no text, or "".
	Problem string
}

// md renders article markdown. Raw HTML in it is dropped and dangerous
// link targets (javascript: and the like) are blanked, since WithUnsafe is
// not set, so stored text cannot inject markup or script.
var md = goldmark.New(goldmark.WithExtensions(extension.Table, extension.Strikethrough))

// markdown renders src as HTML.
func markdown(src string) templ.Component {
	return templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
		return md.Convert([]byte(src), w)
	})
}
