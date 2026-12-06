# Lectern

Self-hosted read-later and feed reader: one Go binary, server-rendered with templ + Datastar, SQLite or Postgres. The skeleton (store, auth, web, i18n, chart) started as a copy of [mise](https://github.com/raphi011/mise) and keeps its conventions.

The checkout folder may be called `readly`; the module, binary, image and repository are `lectern`.

`origin` is <https://github.com/raphi011/lectern> (public; CI and the release workflow run there).

Screen designs: <https://claude.ai/artifact/UBy5fXvT5FN4HZT6rQQFpe>. The CSS tokens come from it.

## Done means

1. `mise run gen` after any `.templ` edit; commit the generated `*_templ.go` (CI fails on stale ones).
2. `mise run lint` reports 0 issues.
3. `mise run test` passes on **both** engines; CI runs `go test -race ./...`, so run that before pushing. A `--- SKIP: .../postgres` line means Postgres did not run: set `LECTERN_TEST_POSTGRES_URL`, or point testcontainers at Docker (`DOCKER_HOST`, plus `TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock` for Docker in a VM).
4. UI changes checked in a browser at phone width (375 px) and desktop.

The Stop hook (`.claude/hooks/stop.sh`) runs `gen`, `fix` and `lint` when a turn ends with changed code.

## Conventions the code won't tell you

- **Two dialects, one schema.** Every migration exists in `sqlite/` and `postgres/` with the same number; `TestSchemaParity` compares them. SQL is written once with `?` placeholders. Bind every timestamp from Go (`store.T`), never `CURRENT_TIMESTAMP`/`now()`.
- **User scoping.** Every table holding a user's data carries `user_id`. Handlers get a `store.Scoped` from `db.Scope(ctx)` and filter every query on `UserID()`; `ScopeFor`/`System` are lint-restricted to `internal/{jobs,auth}`. Nothing is shared between users: a feed two users follow is two rows, fetched twice.
- **Writes are POST.** Register state-changing routes with `router.write`; Datastar writes use `@post`. CSRF protection only covers non-GET methods.
- **Works without JavaScript.** Every page and form has a plain HTML path (links, form posts); Datastar enhances it. Web tests exercise the plain path.
- **Every string is translated.** Use `i18n.T(ctx, key)`; add keys to both `internal/i18n/locales/en.json` and `de.json` (flat keys, same format verbs). `TestKeysUsedExist` type-checks key literals.
- **Domain owns rules.** `internal/<domain>` holds SQL and validation (returning `FieldErrors` keyed by form field); `internal/web` parses requests and renders; `internal/ui` is templ components and view structs.
- **CSS tokens.** Colours are custom properties in `internal/ui/static/css/app.css` with light and dark values; phone layout first, sidebar from `900px`. Article text uses `--font-read`.
- **Accounts.** First-run setup makes the first visitor the admin, with a password. Single sign-on creates a member account on first sign-in and never matches an existing account by username or email; who may sign in is decided at the provider. A session slides 30 days and ends 90 days after sign-in at the latest (`auth.MaxSessionAge`), which is what makes removal at the provider take effect. API tokens (OPDS) stop working once their owner has not signed in for that long (`users.signed_in_at`), for the same reason.
- **First visitor is admin.** Until setup is done, whoever reaches `/setup` first owns the instance. Never expose a fresh instance publicly before setup.
- **Signed history.** Release tags are deployed under a strict GPG policy: every ancestor of a release tag must carry a trusted maintainer signature. Never merge with `gh pr merge` or GitHub's merge buttons. Merge locally (`git merge --no-ff -S`) and push. Before tagging, `git log --format='%h %G? %s' <last-tag>..HEAD` must show `G` on every commit.
- **Releases.** Bump `version` and `appVersion` in `charts/lectern/Chart.yaml` in a signed commit, push `main`, then push a signed tag `git tag -s vX.Y.Z`.
- **Tools** are pinned in `mise.toml` (`mise run gen|fix|lint|test|run`). Leave the host environment as it is.

## Product decisions

Settled; change them only with the owner.

- **Storage.** Article text is markdown in the database. The fetched HTML (compressed) and images (named by content hash, 10 MB cap, no resizing) live under the data directory.
- **One article table.** A feed entry and a saved article are the same row in different states. Saving runs the full fetch and image copy. Unsaved feed entries are only link and metadata, and are kept until the feed is unfollowed. A feed can save every entry, with default tags.
- **Fetching.** Plain HTTP first. Headless Chrome is a separate Deployment, used when plain fetch extracts too little or a source asks for it. No evasion of bot challenges: such sites are saved from the user's own browser with the bookmarklet.
- **Sites without a feed.** A stored rule per source: list page, selector for post links, optional title and date selectors. Detection order: feed advertised by the page, sitemap, repeating-link heuristic; the user confirms a preview and may edit selectors. An LLM may later write the same rule format; it never runs per fetch.
- **Polling.** Feeds hourly with conditional requests, site rules every 6 hours, backoff on errors, in-process on one replica.
- **Reading.** Library, Feeds, Tags, Search. Tags are flat. Archive, star, full-text search (FTS5 on SQLite, tsvector on Postgres, behind one function), reading position.
- **Export.** One EPUB per article, an "all unread" digest EPUB, and an OPDS 1.2 catalog (Unread, Starred, per tag) with HTTP Basic auth using an API token.
- **Capture.** Paste a link, REST API token, bookmarklet, web share target, MCP (`save_url`, `search_articles`, `get_article`, `reextract_article`, `tag_article`, `list_feeds`, `add_feed`).
- **Import.** OPML in and out; Instapaper CSV (folders become tags, Archive becomes archived, saved date kept, every link re-fetched at a throttled rate).
- **Not in v1.** Offline reading, highlights, PDFs, video, email newsletters, LLM summaries or tagging, sharing between users.

## Build order

1. Save a link and read it. (Skeleton and accounts exist.)
2. Feeds, OPML, Instapaper import.
3. Sites without a feed.
4. EPUB and OPDS.
5. Headless Chrome, bookmarklet, API tokens, MCP.
