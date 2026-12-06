package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/text/language"

	"github.com/raphi011/lectern/internal/article"
	"github.com/raphi011/lectern/internal/auth"
	"github.com/raphi011/lectern/internal/buildinfo"
	"github.com/raphi011/lectern/internal/feed"
	"github.com/raphi011/lectern/internal/form"
	"github.com/raphi011/lectern/internal/i18n"
	"github.com/raphi011/lectern/internal/store"
)

// The MCP endpoint offers AI agents the library as tools, over the
// streamable HTTP transport. It takes API tokens as Bearer credentials,
// never the session cookie. It is stateless: every request gets its own
// server, bound to the token's user, so nothing is kept between requests.

const mcpPath = "/mcp"

// mcpInstructions tell the agent what the server is for.
const mcpInstructions = `Lectern is one person's read-later library and feed reader.
Saved articles are in the library: unread until archived, optionally starred, with flat tags.
Ids are UUIDs that tools return. Article text is markdown.
Feeds bring in entries that are not saved until the person saves them; add_feed follows a feed.`

// mcpMaxBody bounds an MCP request; tool arguments are small.
const mcpMaxBody = 1 << 20

func (s *Server) mcpRoutes(r *router) {
	schemas := mcp.NewSchemaCache()
	h := s.mcpAuth(mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		id, _ := auth.FromContext(r.Context())
		return s.mcpServer(id, i18n.Locale(r.Context()), schemas)
	}, &mcp.StreamableHTTPOptions{
		Stateless:           true,
		JSONResponse:        true,
		Logger:              s.log,
		MaxRequestBodyBytes: mcpMaxBody,
	}))
	r.write(http.MethodPost, mcpPath, h)
	// Stateless servers offer no stream to GET and no session to DELETE;
	// the transport answers 405.
	r.read(mcpPath, h)
	r.write(http.MethodDelete, mcpPath, h)
}

// mcpAuth signs MCP requests in by their Bearer API token, in place of any
// session, and answers 401 without a valid one.
func (s *Server) mcpAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		var id *auth.Identity
		var err error
		if ok {
			id, err = s.auth.AuthenticateToken(r.Context(), token)
		}
		switch {
		case !ok || errors.Is(err, auth.ErrNoToken):
			w.Header().Set("WWW-Authenticate", `Bearer realm="Lectern"`)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "send an API token as Authorization: Bearer <token>"})
		case err != nil:
			s.serverError(w, r, err)
		default:
			// recordRoute ran before the token was known.
			requestInfo(r).user = id.UserID
			ctx := auth.WithIdentity(r.Context(), id)
			ctx = i18n.WithLocale(ctx, i18n.Match(id.Language, r.Header.Get("Accept-Language")))
			next.ServeHTTP(w, r.WithContext(ctx))
		}
	})
}

// toolMessage is an error message written for the agent to read.
type toolMessage string

func (m toolMessage) Error() string { return string(m) }

// toolErr turns an operation's error into the message the agent sees:
// validation errors with their fields, not-found, messages as they are.
// Anything else is logged and hidden.
func (s *Server) toolErr(ctx context.Context, tool string, err error) error {
	var msg toolMessage
	var fe form.FieldErrors
	switch {
	case errors.As(err, &msg):
		return msg
	case errors.As(err, &fe):
		fields := make([]string, 0, len(fe))
		for f := range fe {
			fields = append(fields, f)
		}
		slices.Sort(fields)
		var b strings.Builder
		b.WriteString("Some arguments need another look:")
		for _, f := range fields {
			b.WriteString("\n- " + f + ": " + i18n.T(ctx, fe[f]))
		}
		return toolMessage(b.String())
	case errors.Is(err, article.ErrNoPage):
		return toolMessage("Nothing to extract: the article has no stored page.")
	case errors.Is(err, article.ErrImagesLost):
		return toolMessage("Left as it is: some of its images can no longer be fetched.")
	case errors.Is(err, article.ErrNotFound), errors.Is(err, feed.ErrNotFound):
		return toolMessage("Not found: no such id in this library.")
	default:
		s.log.ErrorContext(ctx, "mcp tool failed", slog.String("tool", tool), slog.Any("err", err))
		return toolMessage("Something went wrong.")
	}
}

// mcpID parses an id argument.
func mcpID(field, v string) (uuid.UUID, error) {
	id, err := uuid.Parse(v)
	if err != nil {
		return uuid.Nil, toolMessage(field + " is not an id; use one a tool returned.")
	}
	return id, nil
}

// Tool inputs. Descriptions in jsonschema tags reach the agent.

type mcpSaveIn struct {
	URL  string   `json:"url" jsonschema:"the link to save, starting with http:// or https://"`
	Tags []string `json:"tags,omitempty" jsonschema:"tags to add to the article"`
}

type mcpSearchIn struct {
	Query  string `json:"query,omitempty" jsonschema:"words that must all appear in the article (title, site, author or text), best matches first; searches every saved article, archived ones too. Leave out to list a view instead"`
	View   string `json:"view,omitempty" jsonschema:"without query: unread (default), starred or archive, newest first"`
	Tag    string `json:"tag,omitempty" jsonschema:"without query: only articles with this tag"`
	Cursor string `json:"cursor,omitempty" jsonschema:"next_cursor of the previous page, for the following page"`
}

type mcpIDIn struct {
	ID string `json:"id" jsonschema:"the article's id"`
}

type mcpTagIn struct {
	ID   string   `json:"id" jsonschema:"the article's id"`
	Tags []string `json:"tags" jsonschema:"tags to add; tags it has stay, unknown tags are created"`
}

type mcpFeedIn struct {
	URL string `json:"url" jsonschema:"the feed's address, or a page that advertises one"`
}

type mcpNoIn struct{}

// Tool outputs.

type mcpArticle struct {
	ID          string     `json:"id"`
	URL         string     `json:"url"`
	Title       string     `json:"title"`
	Site        string     `json:"site"`
	Author      string     `json:"author,omitempty"`
	Excerpt     string     `json:"excerpt,omitempty"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
	SavedAt     *time.Time `json:"saved_at,omitempty"`
	Minutes     int        `json:"minutes" jsonschema:"reading time"`
	Status      string     `json:"status" jsonschema:"pending (not fetched yet), done, or failed (no text)"`
	Error       string     `json:"error,omitempty" jsonschema:"why fetching failed"`
	Starred     bool       `json:"starred"`
	Archived    bool       `json:"archived"`
}

type mcpArticleList struct {
	Articles   []mcpArticle `json:"articles"`
	NextCursor string       `json:"next_cursor,omitempty" jsonschema:"pass as cursor for the next page; absent on the last page"`
}

type mcpArticleText struct {
	mcpArticle
	Tags     []string `json:"tags"`
	Markdown string   `json:"markdown" jsonschema:"the article text"`
}

type mcpTags struct {
	Tags []string `json:"tags"`
}

type mcpFeed struct {
	ID      string `json:"id"`
	Kind    string `json:"kind" jsonschema:"feed, or site for a site without a feed"`
	URL     string `json:"url"`
	Title   string `json:"title"`
	SiteURL string `json:"site_url,omitempty"`
	Open    int    `json:"open_entries" jsonschema:"entries neither saved nor archived"`
	Error   string `json:"error,omitempty" jsonschema:"why the last fetch failed"`
}

type mcpFeedList struct {
	Feeds []mcpFeed `json:"feeds"`
}

func toMCPArticle(a article.Article) mcpArticle {
	t := func(st *store.Time) *time.Time {
		if st == nil {
			return nil
		}
		return &st.Time
	}
	return mcpArticle{
		ID: a.ID.String(), URL: a.URL, Title: a.Title, Site: a.Site, Author: a.Author, Excerpt: a.Excerpt,
		PublishedAt: t(a.PublishedAt), SavedAt: t(a.SavedAt), Minutes: a.Minutes(),
		Status: string(a.FetchStatus), Error: string(a.FetchError),
		Starred: a.StarredAt != nil, Archived: a.ArchivedAt != nil,
	}
}

func toMCPFeed(f feed.Feed) mcpFeed {
	return mcpFeed{ID: f.ID.String(), Kind: f.Kind, URL: f.URL, Title: f.Title, SiteURL: f.SiteURL, Open: f.Open, Error: string(f.FetchError)}
}

func boolPtr(b bool) *bool { return &b }

var (
	readOnly = &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: boolPtr(false)}
	tagging  = &mcp.ToolAnnotations{DestructiveHint: boolPtr(false), IdempotentHint: true, OpenWorldHint: boolPtr(false)}
	// fetching adds to the library and reads from the web.
	fetching = &mcp.ToolAnnotations{DestructiveHint: boolPtr(false), IdempotentHint: true, OpenWorldHint: boolPtr(true)}
)

// addTool registers a tool whose handler runs as id, in lang, with the
// user's scope.
func addTool[In, Out any](s *Server, srv *mcp.Server, id *auth.Identity, lang language.Tag, t *mcp.Tool,
	do func(context.Context, store.Scoped, In) (Out, error),
) {
	mcp.AddTool(srv, t, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		ctx = i18n.WithLocale(auth.WithIdentity(ctx, id), lang)
		var out Out
		sc, err := s.db.Scope(ctx)
		if err == nil {
			out, err = do(ctx, sc, in)
		}
		if err != nil {
			var zero Out
			return nil, zero, s.toolErr(ctx, t.Name, err)
		}
		return nil, out, nil
	})
}

// mcpServer builds the tools for one request's user.
func (s *Server) mcpServer(id *auth.Identity, lang language.Tag, schemas *mcp.SchemaCache) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "lectern", Title: "Lectern", Version: buildinfo.Version()},
		&mcp.ServerOptions{Instructions: mcpInstructions, SchemaCache: schemas})

	addTool(s, srv, id, lang, &mcp.Tool{Name: "save_url", Title: "Save link",
		Description: "Save a link to the library and fetch its text, optionally adding tags. A link saved before moves back to unread. " +
			"A failed fetch is not an error: the article's status says failed and error says why.",
		Annotations: fetching},
		func(ctx context.Context, sc store.Scoped, in mcpSaveIn) (mcpArticle, error) {
			tags, err := parseMCPTags(in.Tags)
			if err != nil {
				return mcpArticle{}, err
			}
			articleID, err := s.articles.Save(ctx, sc, in.URL)
			if err != nil {
				return mcpArticle{}, err
			}
			if err := article.Tag(ctx, sc, articleID, tags, s.now()); err != nil {
				return mcpArticle{}, err
			}
			a, err := article.Get(ctx, sc, articleID)
			return toMCPArticle(a), err
		})
	addTool(s, srv, id, lang, &mcp.Tool{Name: "search_articles", Title: "Search articles",
		Description: "Find saved articles by words in them, or list unread, starred or archived ones, optionally by tag. " +
			"Returns up to 50 articles per page without their text; use get_article to read one.",
		Annotations: readOnly},
		func(ctx context.Context, sc store.Scoped, in mcpSearchIn) (mcpArticleList, error) {
			var found []article.Article
			var next string
			var err error
			if strings.TrimSpace(in.Query) != "" {
				found, next, err = article.Search(ctx, sc, in.Query, in.Cursor)
			} else {
				found, next, err = article.List(ctx, sc, article.ParseView(in.View), in.Tag, in.Cursor)
			}
			out := mcpArticleList{Articles: []mcpArticle{}, NextCursor: next}
			for _, a := range found {
				out.Articles = append(out.Articles, toMCPArticle(a))
			}
			return out, err
		})
	addTool(s, srv, id, lang, &mcp.Tool{Name: "get_article", Title: "Get article",
		Description: "One article with its tags and its text as markdown.", Annotations: readOnly},
		func(ctx context.Context, sc store.Scoped, in mcpIDIn) (mcpArticleText, error) {
			articleID, err := mcpID("id", in.ID)
			if err != nil {
				return mcpArticleText{}, err
			}
			a, err := article.Get(ctx, sc, articleID)
			if err != nil {
				return mcpArticleText{}, err
			}
			tags, err := article.Tags(ctx, sc, articleID)
			return mcpArticleText{mcpArticle: toMCPArticle(a), Tags: nonNil(tags), Markdown: a.Markdown}, err
		})
	addTool(s, srv, id, lang, &mcp.Tool{Name: "reextract_article", Title: "Extract article again",
		Description: "Replace an article's text with a new extraction of its stored page, after the extractor improved. " +
			"Title and tags stay; images are fetched again, and an article that would lose some is left as it is.",
		Annotations: fetching},
		func(ctx context.Context, sc store.Scoped, in mcpIDIn) (mcpArticle, error) {
			articleID, err := mcpID("id", in.ID)
			if err != nil {
				return mcpArticle{}, err
			}
			if err := s.articles.Reextract(ctx, sc, articleID); err != nil {
				return mcpArticle{}, err
			}
			a, err := article.Get(ctx, sc, articleID)
			return toMCPArticle(a), err
		})
	addTool(s, srv, id, lang, &mcp.Tool{Name: "tag_article", Title: "Tag article",
		Description: "Add tags to an article. Returns all its tags.", Annotations: tagging},
		func(ctx context.Context, sc store.Scoped, in mcpTagIn) (mcpTags, error) {
			articleID, err := mcpID("id", in.ID)
			if err != nil {
				return mcpTags{}, err
			}
			tags, err := parseMCPTags(in.Tags)
			if err != nil {
				return mcpTags{}, err
			}
			if _, err := article.Get(ctx, sc, articleID); err != nil {
				return mcpTags{}, err
			}
			if err := article.Tag(ctx, sc, articleID, tags, s.now()); err != nil {
				return mcpTags{}, err
			}
			all, err := article.Tags(ctx, sc, articleID)
			return mcpTags{Tags: nonNil(all)}, err
		})
	addTool(s, srv, id, lang, &mcp.Tool{Name: "list_feeds", Title: "List feeds",
		Description: "The feeds and sites the person follows, with how many entries wait to be read.", Annotations: readOnly},
		func(ctx context.Context, sc store.Scoped, _ mcpNoIn) (mcpFeedList, error) {
			feeds, err := feed.List(ctx, sc)
			out := mcpFeedList{Feeds: []mcpFeed{}}
			for _, f := range feeds {
				out.Feeds = append(out.Feeds, toMCPFeed(f))
			}
			return out, err
		})
	addTool(s, srv, id, lang, &mcp.Tool{Name: "add_feed", Title: "Follow feed",
		Description: "Follow a feed, given its address or a page that links to one. Following one already followed returns it. " +
			"Sites without a feed are added in the app, where the person confirms how their posts are found.",
		Annotations: fetching},
		func(ctx context.Context, sc store.Scoped, in mcpFeedIn) (mcpFeed, error) {
			feedID, err := s.feeds.Add(ctx, sc, in.URL)
			if errors.Is(err, feed.ErrNoFeed) {
				return mcpFeed{}, toolMessage("The page advertises no feed. The person can follow it as a site in the app.")
			}
			if err != nil {
				return mcpFeed{}, err
			}
			f, err := feed.Get(ctx, sc, feedID)
			return toMCPFeed(f), err
		})
	return srv
}

// parseMCPTags checks tag names as the app does.
func parseMCPTags(in []string) ([]string, error) {
	for _, t := range in {
		if strings.Contains(t, ",") {
			return nil, toolMessage("tags: a tag cannot contain a comma.")
		}
	}
	tags, ok := article.ParseTags(strings.Join(in, ","))
	if !ok {
		return nil, form.FieldErrors{"tags": "article.error.tags"}
	}
	return tags, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
