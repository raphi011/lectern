// Package extract turns a fetched page into an article: readability picks
// the main content, its images are handed to the caller to store, and the
// result is converted to markdown.
package extract

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"codeberg.org/readeck/go-readability/v2"
	"github.com/JohannesKaufmann/html-to-markdown/v2/converter"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/base"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/commonmark"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/strikethrough"
	"github.com/JohannesKaufmann/html-to-markdown/v2/plugin/table"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/net/html/charset"
)

// ErrNoContent means readability found no article on the page.
var ErrNoContent = errors.New("extract: no readable content")

// Article is what was extracted from a page.
type Article struct {
	Title   string
	Site    string
	Author  string
	Excerpt string
	// Published is nil when the page does not say.
	Published *time.Time
	Markdown  string
	WordCount int
}

// Images receives the absolute URLs of the article's images and returns
// the src each is to be shown with. Images missing from the result are
// dropped.
type Images func(urls []string) map[string]string

// Page extracts the article from a page. contentType is the response's,
// for its charset; pageURL is where the page was fetched from (after
// redirects), for resolving relative links.
func Page(body []byte, contentType string, pageURL *url.URL, images Images) (Article, error) {
	r, err := charset.NewReader(bytes.NewReader(body), contentType)
	if err != nil {
		return Article{}, fmt.Errorf("extract: decode: %w", err)
	}
	doc, err := html.Parse(r)
	if err != nil {
		return Article{}, fmt.Errorf("extract: parse: %w", err)
	}
	tagCodeLanguages(doc)
	tidy(doc)
	parser := readability.NewParser()
	// The converter reads a code block's language from its class.
	parser.KeepClasses = true
	art, err := parser.ParseAndMutate(doc, pageURL)
	if err != nil {
		return Article{}, fmt.Errorf("extract: readability: %w", err)
	}
	if art.Node == nil {
		return Article{}, ErrNoContent
	}

	rewriteImages(art.Node, pageURL, images)
	dropEmptyLinks(art.Node)

	conv := converter.NewConverter(converter.WithPlugins(
		base.NewBasePlugin(),
		commonmark.NewCommonmarkPlugin(),
		strikethrough.NewStrikethroughPlugin(),
		table.NewTablePlugin(),
	))
	md, err := conv.ConvertNode(art.Node)
	if err != nil {
		return Article{}, fmt.Errorf("extract: markdown: %w", err)
	}

	a := Article{
		Title:     oneLine(art.Title()),
		Site:      oneLine(art.SiteName()),
		Author:    oneLine(art.Byline()),
		Excerpt:   oneLine(art.Excerpt()),
		Markdown:  strings.TrimSpace(string(md)),
		WordCount: countWords(art.Node),
	}
	if a.Site == "" {
		a.Site = strings.TrimPrefix(pageURL.Hostname(), "www.")
	}
	if a.Title == "" {
		a.Title = pageURL.Hostname() + pageURL.EscapedPath()
	}
	if t, err := art.PublishedTime(); err == nil && !t.IsZero() {
		a.Published = &t
	}
	if a.Markdown == "" {
		return Article{}, ErrNoContent
	}
	return a, nil
}

// Canonical returns the address a page gives for itself in
// <link rel="canonical">, or "" when it has none that is an http(s) URL.
func Canonical(body []byte) string {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return ""
	}
	var href string
	walk(doc, func(n *html.Node) {
		if href == "" && n.DataAtom == atom.Link && strings.EqualFold(strings.TrimSpace(attr(n, "rel")), "canonical") {
			href = strings.TrimSpace(attr(n, "href"))
		}
	})
	if u, err := url.Parse(href); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return href
}

// langPrefixes are the class prefixes highlighters put before a code
// block's language: Prism and highlight.js, CommonMark renderers, GitHub.
var langPrefixes = []string{"language-", "lang-", "highlight-source-", "highlight-text-"}

// langName is what a language may look like, so that it is safe after a
// markdown fence.
var langName = regexp.MustCompile(`^[a-z0-9][a-z0-9+#._-]{0,31}$`)

// tagCodeLanguages leaves every pre with the class language-x when the page
// says what language it holds, and without a class otherwise; code elements
// in it lose theirs. Pages say it in several ways, the converter reads one.
func tagCodeLanguages(root *html.Node) {
	walk(root, func(pre *html.Node) {
		if pre.DataAtom != atom.Pre {
			return
		}
		lang := codeLanguage(pre)
		walk(pre, func(n *html.Node) {
			if n.DataAtom == atom.Code {
				removeAttr(n, "class")
			}
		})
		if lang == "" {
			removeAttr(pre, "class")
			return
		}
		setAttr(pre, "class", "language-"+lang)
	})
}

// codeLanguage is the language named on a pre, a code element in it, or a
// wrapper around it. Wrappers count up to three levels and only while they
// hold no other pre, which keeps a class of the whole page out.
func codeLanguage(pre *html.Node) string {
	if lang := nodeLanguage(pre); lang != "" {
		return lang
	}
	var lang string
	walk(pre, func(n *html.Node) {
		if lang == "" && n.DataAtom == atom.Code {
			lang = nodeLanguage(n)
		}
	})
	for p, i := pre.Parent, 0; lang == "" && p != nil && p.Type == html.ElementNode && i < 3; p, i = p.Parent, i+1 {
		if countPre(p, 2) > 1 {
			break
		}
		lang = nodeLanguage(p)
	}
	return lang
}

// nodeLanguage is the language an element names in data-language or
// data-lang (Shiki, Chroma) or in a class with one of langPrefixes.
func nodeLanguage(n *html.Node) string {
	candidates := []string{attr(n, "data-language"), attr(n, "data-lang")}
	for _, class := range strings.Fields(attr(n, "class")) {
		for _, prefix := range langPrefixes {
			if rest, ok := strings.CutPrefix(class, prefix); ok {
				candidates = append(candidates, rest)
			}
		}
	}
	for _, c := range candidates {
		if c = strings.ToLower(strings.TrimSpace(c)); c != "none" && langName.MatchString(c) {
			return c
		}
	}
	return ""
}

// superscript maps the digits of a footnote marker to characters that
// stay raised in markdown.
var superscript = strings.NewReplacer("0", "⁰", "1", "¹", "2", "²", "3", "³", "4", "⁴",
	"5", "⁵", "6", "⁶", "7", "⁷", "8", "⁸", "9", "⁹")

// tidy removes what pages add around their text for their own display and
// markdown would show as text: the links headings carry to themselves, the
// line numbers beside code, the markup highlighters put in code, line
// breaks in table cells (which make the converter give up on the table),
// and the sup around a footnote number.
func tidy(root *html.Node) {
	var anchors, gutters, code, breaks, sups []*html.Node
	walk(root, func(n *html.Node) {
		switch n.DataAtom {
		case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
			walk(n, func(a *html.Node) {
				if a.DataAtom == atom.A && strings.HasPrefix(attr(a, "href"), "#") {
					anchors = append(anchors, a)
				}
			})
		case atom.Pre:
			if isGutter(n) {
				gutters = append(gutters, n)
			} else if ancestor(n, atom.Pre) == nil {
				code = append(code, n)
			}
		case atom.Br:
			if cell := ancestor(n, atom.Td, atom.Th); cell != nil && ancestor(n, atom.Pre) == nil {
				breaks = append(breaks, n)
			}
		case atom.Sup:
			if t := strings.TrimSpace(text(n)); t != "" && len(t) <= 3 && strings.Trim(t, "0123456789") == "" && ancestor(n, atom.Pre, atom.Code) == nil {
				sups = append(sups, n)
			}
		}
	})
	for _, a := range anchors {
		if a.Parent == nil {
			continue // seen before, under a heading inside a heading
		}
		heading := ancestor(a, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6)
		label := strings.TrimSpace(text(a))
		rest := strings.TrimSpace(strings.Replace(text(heading), text(a), "", 1))
		switch {
		case rest == "":
			// The heading is the link: keep its words.
			for c := a.FirstChild; c != nil; c = a.FirstChild {
				a.RemoveChild(c)
				a.Parent.InsertBefore(c, a)
			}
			a.Parent.RemoveChild(a)
		case !strings.ContainsFunc(label, isWord), attr(a, "href") == "#"+attr(heading, "id"):
			// A mark or a label beside the heading's words.
			a.Parent.RemoveChild(a)
		}
	}
	for _, n := range gutters {
		n.Parent.RemoveChild(n)
	}
	for _, n := range code {
		flattenCode(n)
	}
	for _, n := range breaks {
		n.Parent.InsertBefore(&html.Node{Type: html.TextNode, Data: " "}, n)
		n.Parent.RemoveChild(n)
	}
	for _, n := range sups {
		walk(n, func(t *html.Node) {
			if t.Type == html.TextNode {
				t.Data = superscript.Replace(t.Data)
			}
		})
	}
}

// flattenCode leaves only the text of pre's code in it, inside one code
// element. Highlighters mark a line with a br or a block element, often
// followed by a newline as well, which the converter would make two.
func flattenCode(pre *html.Node) {
	var b strings.Builder
	breaks := 0 // line ends marked up, not yet written
	var visit func(n *html.Node)
	visit = func(n *html.Node) {
		switch {
		case n.Type == html.TextNode:
			if breaks > 0 && (strings.HasPrefix(n.Data, "\n") || strings.HasPrefix(n.Data, "\r\n")) {
				breaks--
			}
			b.WriteString(strings.Repeat("\n", breaks))
			breaks = 0
			b.WriteString(n.Data)
			return
		case n.DataAtom == atom.Br:
			breaks++
			return
		}
		// A block starts and ends a line unless the text already did.
		block := isBlock(n)
		lineOpen := func() bool { return breaks == 0 && b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") }
		if block && lineOpen() {
			breaks = 1
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
		if block && lineOpen() {
			breaks = 1
		}
	}
	for c := pre.FirstChild; c != nil; c = c.NextSibling {
		visit(c)
	}
	for c := pre.FirstChild; c != nil; c = pre.FirstChild {
		pre.RemoveChild(c)
	}
	code := &html.Node{Type: html.ElementNode, Data: "code", DataAtom: atom.Code}
	code.AppendChild(&html.Node{Type: html.TextNode, Data: b.String()})
	pre.AppendChild(code)
}

// isBlock reports whether n is an element that starts a line of its own.
func isBlock(n *html.Node) bool {
	switch n.DataAtom {
	case atom.Div, atom.P, atom.Li, atom.Tr, atom.Table, atom.Ul, atom.Ol, atom.Section:
		return true
	}
	return n.Type == html.ElementNode && strings.Contains(strings.ReplaceAll(attr(n, "style"), " ", ""), "display:block")
}

// isGutter reports whether a pre holds only the line numbers of the code
// beside it: counting up by one, and more than one of them unless another
// pre shares its table row.
func isGutter(pre *html.Node) bool {
	fields := strings.Fields(text(pre))
	if len(fields) == 0 {
		return false
	}
	prev := 0
	for i, f := range fields {
		n, err := strconv.Atoi(f)
		if err != nil || (i > 0 && n != prev+1) {
			return false
		}
		prev = n
	}
	if len(fields) > 1 {
		return true
	}
	row := ancestor(pre, atom.Tr)
	return row != nil && countPre(row, 2) > 1
}

// countPre counts the pre elements in n, stopping at limit: a page of
// thousands of code blocks is otherwise walked once for each of them.
func countPre(n *html.Node, limit int) int {
	count := 0
	if n.DataAtom == atom.Pre {
		count = 1
	}
	for c := n.FirstChild; c != nil && count < limit; c = c.NextSibling {
		count += countPre(c, limit-count)
	}
	return count
}

// dropEmptyLinks removes links that show nothing: no text and no image,
// as an icon link or the wrapper of a dropped image leaves behind.
func dropEmptyLinks(root *html.Node) {
	var empty []*html.Node
	walk(root, func(n *html.Node) {
		if n.DataAtom != atom.A || strings.TrimSpace(text(n)) != "" {
			return
		}
		img := false
		walk(n, func(c *html.Node) { img = img || c.DataAtom == atom.Img })
		if !img && n.Parent != nil {
			empty = append(empty, n)
		}
	})
	for _, n := range empty {
		n.Parent.RemoveChild(n)
	}
}

func isWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// text is the text in n.
func text(n *html.Node) string {
	var b strings.Builder
	walk(n, func(c *html.Node) {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
		}
	})
	return b.String()
}

// ancestor is the nearest element around n that is one of atoms, or nil.
func ancestor(n *html.Node, atoms ...atom.Atom) *html.Node {
	for p := n.Parent; p != nil; p = p.Parent {
		if slices.Contains(atoms, p.DataAtom) {
			return p
		}
	}
	return nil
}

// rewriteImages points every img at the src images returns for it and
// removes the rest, along with srcset and picture sources: only the one
// stored copy is shown.
func rewriteImages(root *html.Node, pageURL *url.URL, images Images) {
	var imgs []*html.Node
	var drop []*html.Node
	walk(root, func(n *html.Node) {
		switch n.DataAtom {
		case atom.Img:
			imgs = append(imgs, n)
		case atom.Source:
			drop = append(drop, n)
		}
	})
	srcs := map[*html.Node]string{}
	var urls []string
	seen := map[string]bool{}
	for _, n := range imgs {
		src := imageSrc(n, pageURL)
		if src == "" {
			drop = append(drop, n)
			continue
		}
		srcs[n] = src
		if !seen[src] {
			seen[src] = true
			urls = append(urls, src)
		}
	}
	var local map[string]string
	if len(urls) > 0 {
		local = images(urls)
	}
	for n, src := range srcs {
		to, ok := local[src]
		if !ok {
			drop = append(drop, n)
			continue
		}
		setAttr(n, "src", to)
		removeAttr(n, "srcset")
		removeAttr(n, "sizes")
	}
	for _, n := range drop {
		if n.Parent != nil {
			n.Parent.RemoveChild(n)
		}
	}
}

// imageSrc returns the absolute http(s) URL an img shows: its src, else the
// first candidate of its srcset.
func imageSrc(n *html.Node, pageURL *url.URL) string {
	src := strings.TrimSpace(attr(n, "src"))
	if src == "" {
		if f := strings.Fields(attr(n, "srcset")); len(f) > 0 {
			src = strings.TrimSuffix(f[0], ",")
		}
	}
	if src == "" {
		return ""
	}
	u, err := pageURL.Parse(src)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "" // data: placeholders and the like
	}
	u.Fragment = ""
	return u.String()
}

func countWords(root *html.Node) int {
	n := 0
	walk(root, func(node *html.Node) {
		if node.Type == html.TextNode {
			n += len(strings.Fields(node.Data))
		}
	})
	return n
}

func walk(n *html.Node, fn func(*html.Node)) {
	fn(n)
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c, fn)
	}
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func setAttr(n *html.Node, key, val string) {
	for i, a := range n.Attr {
		if a.Key == key {
			n.Attr[i].Val = val
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: key, Val: val})
}

func removeAttr(n *html.Node, key string) {
	for i, a := range n.Attr {
		if a.Key == key {
			n.Attr = append(n.Attr[:i], n.Attr[i+1:]...)
			return
		}
	}
}

// oneLine collapses runs of whitespace, line breaks included, to one space:
// pages wrap titles and bylines across lines in their markup.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
