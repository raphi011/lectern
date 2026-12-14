package ui

import (
	"context"
	"io"
	"net/url"

	"github.com/a-h/templ"
	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/yuin/goldmark"
	highlighting "github.com/yuin/goldmark-highlighting/v2"
	"github.com/yuin/goldmark/extension"
)

// LibraryView is the library page: the save form and one list.
type LibraryView struct {
	Form Form
	// View is the list shown: "unread", "starred" or "archive".
	View string
	// Tag limits the list to articles with this tag, if not "".
	Tag      string
	Articles []ArticleRow
	// Next is the link to the following page, or "".
	Next string
}

// SearchView is the search page: the query and what it found.
type SearchView struct {
	// Query is the search as typed, "" before the first search.
	Query    string
	Articles []ArticleRow
	// Next is the link to the following page of results, or "".
	Next string
	// Recent is the articles opened last, shown before the first search.
	Recent []ArticleRow
}

// ArticleRow is one article in a list.
type ArticleRow struct {
	ID string
	// Path is the address of its reader page.
	Path    string
	Title   string
	Site    string
	Excerpt string
	Minutes int
	// Saved is the already-formatted date it was saved.
	Saved    string
	Starred  bool
	Archived bool
	// Failed means fetching it did not work; it has no text yet.
	Failed bool
	// Pending means it is waiting to be fetched.
	Pending bool
}

// ReaderView is one article.
type ReaderView struct {
	ID string
	// Path is the address of this page.
	Path    string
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
	// Position is how far the user has read, in ten-thousandths.
	Position int
	Tags     []string
	// Form is the add-tags form, with its field "tags".
	Form Form
}

// TagRow is one tag on the tags page. Form is its rename form, with field
// "to".
type TagRow struct {
	Name  string
	Count int
	Form  Form
}

// md renders article markdown. Raw HTML in it is dropped and dangerous
// link targets (javascript: and the like) are blanked, since WithUnsafe is
// not set, so stored text cannot inject markup or script.
//
// Code blocks that name their language are highlighted with classes
// (.chroma in app.css); the rest render plain.
var md = goldmark.New(goldmark.WithExtensions(extension.Table, extension.Strikethrough,
	highlighting.NewHighlighting(highlighting.WithFormatOptions(chromahtml.WithClasses(true)))))

// markdown renders src as HTML.
func markdown(src string) templ.Component {
	return templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
		return md.Convert([]byte(src), w)
	})
}

// FeedsView is the feeds page: the feed list beside the entries of every
// feed, or of one feed with its settings.
type FeedsView struct {
	Form  Form
	Feeds []FeedRow
	// Open is how many entries of all feeds wait for the user.
	Open int
	// All shows saved and archived entries too, not only open ones.
	All bool
	// Before is when the page was made, for archiving what it shows.
	Before string
	// Feed is the feed shown, or nil for all of them.
	Feed    *FeedDetail
	Entries []EntryRow
	// Next is the link to the following page of entries, or "".
	Next string
}

// URL is the address of the first page of the list shown, with all set as
// given.
func (v FeedsView) URL(all bool) string {
	return v.PageURL(all, "")
}

// PageURL is URL for the page after the cursor after.
func (v FeedsView) PageURL(all bool, after string) string {
	u := "/feeds"
	if v.Feed != nil {
		u += "/" + v.Feed.ID
	}
	q := url.Values{}
	if all {
		q.Set("all", "1")
	}
	if after != "" {
		q.Set("after", after)
	}
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return u
}

// ArchiveAction is where the archive-all form posts.
func (v FeedsView) ArchiveAction() string {
	if v.Feed != nil {
		return "/feeds/" + v.Feed.ID + "/archive"
	}
	return "/feeds/archive"
}

// Left is how many entries of the list shown are open.
func (v FeedsView) Left() int {
	if v.Feed != nil {
		return v.Feed.Open
	}
	return v.Open
}

// EntryDay is the entries of one date, in list order.
type EntryDay struct {
	Label   string
	Entries []EntryRow
}

// Days groups the entries by date. Entries come newest first, so each
// date's entries are next to each other.
func (v FeedsView) Days() []EntryDay {
	var days []EntryDay
	for _, e := range v.Entries {
		if n := len(days); n == 0 || days[n-1].Label != e.When {
			days = append(days, EntryDay{Label: e.When})
		}
		days[len(days)-1].Entries = append(days[len(days)-1].Entries, e)
	}
	return days
}

// ActiveTitle is the name of the feed shown, for the feed picker.
func (v FeedsView) ActiveTitle(all string) string {
	if v.Feed != nil {
		return v.Feed.Title
	}
	return all
}

// FeedRow is one feed in the list.
type FeedRow struct {
	ID    string
	Title string
	// Note is an already-translated line under the title, or "".
	Note string
	// Problem means Note says checking it fails.
	Problem bool
	// Open is how many of its entries wait for the user.
	Open int
	// Active marks the feed shown beside the list.
	Active bool
}

// FeedDetail is the one feed a feeds page shows: its status and settings.
type FeedDetail struct {
	ID      string
	Title   string
	URL     string
	SiteURL string
	// Status says how checking it goes, already translated.
	Status string
	// Problem means the last check failed.
	Problem bool
	SaveAll bool
	// Site means it is a site read with a rule, not a feed.
	Site bool
	// RuleURL is the page that edits a site's rule; "" for a feed.
	RuleURL string
	Open    int
}

// AddFeedView is the page for following a feed or site.
type AddFeedView struct {
	Form Form
}

// SiteView is the preview of a site without a feed: what detection found,
// the rule and the posts it reads.
type SiteView struct {
	// Form holds the address, the rule and the settings.
	Form Form
	// Checked means the address was fetched; Steps and Entries are its
	// outcome.
	Checked bool
	// Steps say what each detection step found; none for the user's rule.
	Steps []SiteStep
	// Feed is a feed the page advertises, to follow instead.
	Feed    string
	Entries []EntryRow
	SaveAll bool
	// FeedID is the followed site whose rule is edited, or "" when the
	// site is not followed yet.
	FeedID string
}

// SiteStep is one detection step, already translated.
type SiteStep struct {
	Text  string
	Found bool
}

// EntryRow is one entry of a feed.
type EntryRow struct {
	ID string
	// Path is the address of its reader page.
	Path  string
	Title string
	URL   string
	// When is the already-formatted date it was published or found.
	When string
	// Excerpt is the summary the feed sent, or "".
	Excerpt string
	Saved   bool
	// Archived means it was archived without saving it.
	Archived bool
	// Feed is the title of its feed, shown in lists of several feeds.
	Feed string
	// Back is where its buttons return to.
	Back string
}
