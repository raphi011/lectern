package article

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/raphi011/lectern/internal/store"
)

// pgSearchVector is the expression of the Postgres index articles_search;
// the query must repeat it exactly for the index to be used.
const pgSearchVector = `(setweight(to_tsvector('simple', title), 'A') ||
	setweight(to_tsvector('simple', site || ' ' || author), 'B') ||
	to_tsvector('simple', left(markdown, 100000)))`

// Search returns a page of the user's saved articles that contain every
// word of query, best matches first; a title match counts most. Words match
// whole, case ignored. after is the cursor of the previous page, "" for the
// first; next is the cursor of the following page, "" on the last one. A
// query without a letter or digit finds nothing.
func Search(ctx context.Context, sc store.Scoped, query, after string) (articles []Article, next string, err error) {
	words := searchWords(query)
	if len(words) == 0 {
		return nil, "", nil
	}
	offset, _ := strconv.Atoi(after)
	offset = max(offset, 0)
	r := sc.Read()
	var q string
	var args []any
	switch r.Dialect() {
	case store.Postgres:
		q = `SELECT ` + listColumns + ` FROM articles
			WHERE user_id = ? AND saved_at IS NOT NULL AND ` + pgSearchVector + ` @@ plainto_tsquery('simple', ?)
			ORDER BY ts_rank(` + pgSearchVector + `, plainto_tsquery('simple', ?)) DESC, id DESC LIMIT ? OFFSET ?`
		text := strings.Join(words, " ")
		args = []any{sc.UserID(), text, text, PageSize + 1, offset}
	default:
		// Each word is quoted, so FTS5 query syntax in it is plain text.
		quoted := make([]string, len(words))
		for i, w := range words {
			quoted[i] = `"` + strings.ReplaceAll(w, `"`, `""`) + `"`
		}
		q = `WITH hits AS (
				SELECT article_id, bm25(articles_fts, 0, 10, 4, 4, 1) AS rank FROM articles_fts WHERE articles_fts MATCH ?)
			SELECT ` + listColumns + ` FROM articles JOIN hits ON hits.article_id = articles.id
			WHERE user_id = ? AND saved_at IS NOT NULL
			ORDER BY hits.rank, id DESC LIMIT ? OFFSET ?`
		args = []any{strings.Join(quoted, " "), sc.UserID(), PageSize + 1, offset}
	}
	if err := r.Select(ctx, &articles, q, args...); err != nil {
		return nil, "", fmt.Errorf("article: search: %w", err)
	}
	if len(articles) > PageSize {
		articles = articles[:PageSize]
		next = strconv.Itoa(offset + PageSize)
	}
	return articles, next, nil
}

// searchWords splits a query into words that hold a letter or digit. NUL
// and invalid UTF-8 separate words: Postgres refuses them in text, and FTS5
// ends a quoted string at NUL.
func searchWords(query string) []string {
	var words []string
	query = strings.ToValidUTF8(query, " ")
	for _, w := range strings.FieldsFunc(query, func(r rune) bool { return r == 0 || unicode.IsSpace(r) }) {
		if strings.IndexFunc(w, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) >= 0 {
			words = append(words, w)
		}
	}
	return words
}
