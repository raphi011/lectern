# Lectern

Self-hosted read-later and feed reader: one Go binary, server-rendered with templ + Datastar, SQLite or Postgres.

The checkout folder may be called `readly`; the module, binary, image and repository are `lectern`. `origin` is <https://github.com/raphi011/lectern> (public).

## Done means

Tools are pinned in `mise.toml`; run them through `mise run <task>` or `mise exec`, so the host stays as it is.

1. `mise run gen` after any `.templ` edit, and the generated `*_templ.go` committed.
2. `go mod tidy` leaves `go.mod` and `go.sum` unchanged.
3. `mise run lint` reports 0 issues.
4. `go test -race ./...` passes on **both** engines. A `--- SKIP: .../postgres` line means Postgres did not run: set `LECTERN_TEST_POSTGRES_URL`, or point testcontainers at Docker (`DOCKER_HOST`, plus `TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE=/var/run/docker.sock` for Docker in a VM).
5. UI changes checked in a browser at phone width (375 px) and desktop.
6. Chart changes pass `helm lint charts/lectern`.

CI enforces 1 to 4 and 6. The Stop hook runs `gen`, `fix` and `lint` when a turn ends with changed code; the tests are yours to run.

## Rules

### Data

- **Two dialects, one schema.** Every migration exists in `sqlite/` and `postgres/` under the same number; `TestSchemaParity` compares them. Write SQL once, with `?` placeholders. Bind every timestamp from Go with `store.T`.
- **User scoping.** Every table holding a user's data carries `user_id`. Handlers take a `store.Scoped` from `db.Scope(ctx)` and filter every query on `UserID()`. `ScopeFor` and `System` belong to `internal/{jobs,auth}` (lint-enforced). Each user owns their rows outright: a feed two users follow is two rows, fetched twice.
- **Rebuilding a SQLite table** (changing a constraint, column type or foreign key): follow `internal/store/migrations/README.md`. The naive version deletes the referencing rows.

### Web

- **Writes are POST.** Register state-changing routes with `router.write`; Datastar writes use `@post`. CSRF protection covers only non-GET methods.
- **Plain HTML first.** Every page and form works as links and form posts; Datastar enhances that path. Web tests exercise the plain path.
- **Every string is translated.** Use `i18n.T(ctx, key)` and add the key to both `en.json` and `de.json` in `internal/i18n/locales` (flat keys, same format verbs).
- **CSS tokens.** Colours are custom properties in `internal/ui/static/css/app.css`, each with a light and a dark value. Phone layout first, sidebar from `900px`. Article text uses `--font-read`. The tokens come from the screen designs: <https://claude.ai/artifact/UBy5fXvT5FN4HZT6rQQFpe>.

### Code

- **Domain owns rules.** `internal/<domain>` holds SQL and validation, returning `FieldErrors` keyed by form field. `internal/web` parses requests and renders. `internal/ui` is templ components and view structs.
- **Generic mechanisms.** A site that fetches or extracts badly is fixed in the general mechanism, so the fix serves every site with that markup. Per-site knowledge lives only in the rules users store.
- **Skeleton from mise.** Store, auth, web, i18n and chart started as a copy of <https://github.com/raphi011/mise> and keep its conventions; look there for a pattern this repo lacks.

### Accounts

- First-run setup makes the first visitor the admin, with a password.
- Single sign-on creates a member account on first sign-in and always a new one: it matches by provider identity only, so an existing username or email is left alone. Who may sign in is decided at the provider.
- A session slides 30 days and ends at most 90 days after sign-in (`auth.MaxSessionAge`); that limit is what makes removal at the provider take effect. API tokens stop working once their owner has not signed in for that long (`users.signed_in_at`), for the same reason.

## Merging and releasing

Release tags deploy under a strict GPG policy: every ancestor of a release tag carries a trusted maintainer signature.

- **Merge** locally with `git merge --no-ff -S`, then push. `gh pr merge` and GitHub's merge buttons create commits without a maintainer signature, which blocks the next release.
- **Release**: bump `version` and `appVersion` in `charts/lectern/Chart.yaml` in a signed commit and push `main`. Check that `git log --format='%h %G? %s' <last-tag>..HEAD` shows `G` on every commit, then push a signed tag (`git tag -s vX.Y.Z`). The tag runs CI and publishes the image and chart.

## Product decisions

Settled; change them only with the owner.

- **Storage.** Article text is markdown in the database. The fetched HTML (compressed) and images (named by content hash, 10 MB cap, original size) live under the data directory.
- **One article table.** A feed entry and a saved article are the same row in different states. Saving runs the full fetch and image copy. Unsaved feed entries are only link and metadata, kept until the feed is unfollowed. A feed can save every entry, with default tags.
- **Fetching.** Plain HTTP first. Headless Chrome is a separate Deployment, used when plain fetch extracts too little or a source asks for it. A site behind a bot challenge is saved from the user's own browser with the bookmarklet; lectern itself fetches as an honest client.
- **Sites without a feed.** A stored rule per source: list page, selector for post links, optional title and date selectors. Detection order: feed advertised by the page, sitemap, repeating-link heuristic; the user confirms a preview and may edit selectors. An LLM may later write the same rule format, once per source and outside the fetch path.
- **Polling.** Feeds hourly with conditional requests, site rules every 6 hours, backoff on errors, in-process on one replica.
- **Reading.** Library, Feeds, Tags, Search. Tags are flat. Archive, star, full-text search (FTS5 on SQLite, tsvector on Postgres, behind one function), reading position. The search page lists the last opened articles before a search.
- **Addresses.** The reader lives at `/articles/<title slug>-<short id>`. Only the short id (last 12 hex digits of the id, unique per user) finds the article; any other address naming it redirects there. Forms, EPUB, OPDS and MCP use the full id.
- **Delete.** Deleting an article removes its text, tags, stored page and the images no other article of the user shows. An article of a followed feed stays as an archived entry without text, so the feed does not list it as new again.
- **Export.** One EPUB per article, an "all unread" digest EPUB, and an OPDS 1.2 catalog (Unread, Starred, per tag) with HTTP Basic auth using an API token.
- **Capture.** Paste a link, REST API token, bookmarklet, web share target, MCP (tools in `internal/web/mcp.go`).
- **Import.** OPML in and out; Instapaper CSV (folders become tags, Archive becomes archived, saved date kept, every link re-fetched at a throttled rate).
- **Out of scope.** Offline reading, highlights, PDFs, video, email newsletters, LLM summaries or tagging, sharing between users.
