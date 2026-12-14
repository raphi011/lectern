# Lectern

Self-hosted read-later and feed reader: save links, follow feeds, read them as clean text. One Go binary, SQLite or Postgres, server-rendered pages that work without JavaScript, English and German.

## Run

From source, with [mise](https://mise.jdx.dev) providing the pinned Go:

```sh
mise run run
```

Then open <http://localhost:8080>. Data goes to `./data` (a SQLite file unless `LECTERN_DB` says otherwise).

Releases publish a container image for `linux/amd64` and `linux/arm64` and a Helm chart:

```sh
docker run -d --name lectern -p 8080:8080 -v lectern-data:/data ghcr.io/raphi011/lectern:latest
```

```sh
helm install lectern oci://ghcr.io/raphi011/charts/lectern --set baseURL=https://read.example.com
```

The container runs as uid 65532. The chart runs one replica; its settings are documented in [`charts/lectern/values.yaml`](charts/lectern/values.yaml).

## The first visitor becomes the admin

Until setup is done, every page redirects to `/setup`, and whoever submits that form first owns the instance. Finish setup before the address is reachable by anyone else: open it over a port-forward or a private network first, then publish the route.

## Configuration

Every setting is a flag or an environment variable; flags win. `lectern -h` lists them.

| Variable | Default | Meaning |
|---|---|---|
| `LECTERN_DATA_DIR` | `./data` (`/data` in the image) | SQLite database and stored files |
| `LECTERN_DB` | SQLite in the data directory | `sqlite://path` or `postgres://…` |
| `LECTERN_LISTEN` | `:8080` | Listen address |
| `LECTERN_BASE_URL` | asked at setup | Public URL, e.g. `https://read.example.com` |
| `LECTERN_EXTRA_BASE_URLS` | | Further public URLs, comma-separated |
| `LECTERN_TRUSTED_PROXIES` | | CIDRs of reverse proxies whose `X-Forwarded-For` is trusted |
| `LECTERN_LOG_FORMAT`, `LECTERN_LOG_LEVEL` | `json`, `info` | Logging |
| `LECTERN_OIDC_ISSUER`, `LECTERN_OIDC_CLIENT_ID` | | OpenID Connect provider; unset means password sign-in only |
| `LECTERN_OIDC_CLIENT_SECRET` or `LECTERN_OIDC_CLIENT_SECRET_FILE` | | Its client secret |
| `LECTERN_OIDC_NAME` | `SSO` | Label of the "Sign in with …" button |
| `LECTERN_CHROME_URL` | | DevTools endpoint of a headless Chrome (e.g. `http://chrome:9222`) for pages built by scripts |

Behind a reverse proxy, set `LECTERN_TRUSTED_PROXIES`. Without it every request appears to come from the proxy, all users share one sign-in rate limit, and a few wrong passwords from anyone lock sign-in for everyone.

A page whose text only its scripts put there is loaded again in the headless Chrome, when one is set. Lectern does not filter what such a page loads, so let that Chrome reach public addresses only, and only lectern reach it: `docker run --rm -p 127.0.0.1:9222:9222 chromedp/headless-shell` is fine on one machine; in a cluster, use network policies. Sites that refuse lectern are saved with the bookmarklet on the settings page, which sends the page from your own browser.

Single sign-on creates an account for every identity the provider lets through, so restrict who may use the client at the provider. Register `<base URL>/auth/oidc/callback` there as the redirect URI, once per public URL. A session ends 30 days after its last use and at the latest 90 days after sign-in.

## Development

`mise run gen|fix|lint|test`. Conventions and product decisions are in [AGENTS.md](AGENTS.md).

Choose the article font, text size and column width under Settings → Reading. These preferences follow your account across devices. Code samples always use Source Code Pro.

The bundled fonts, Literata, Newsreader, Source Serif 4, Source Sans 3 and Source Code Pro, are licensed under the SIL Open Font License 1.1.
