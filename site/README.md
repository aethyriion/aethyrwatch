# The public page

`aethyrwatch.gg`, on Cloudflare Pages. Plain HTML, CSS and a little JavaScript: what is in `public/` is what is served, there is no build. The design is in Figma, page "Public page".

| Path | What it is |
|---|---|
| `public/index.html` | The page, with its settings: the status address in the head, and the source link, the operator and the contact under "Settings" near the end |
| `public/_headers` | Security headers. No script, font, picture or connection from elsewhere, except the status |
| `public/fonts/` | Subsets made by `tools/fonts`, with their licences |
| `public/og.png` | The picture for link previews, made by `tools/og` from the mark |
| `check` | Refuses a page that is not ready |
| `tests/` | `test_check.py` needs only Python. `test_page.py` also needs playwright and Chromium, and never opens a window |

Look at it: `python3 -m http.server -d public -b 127.0.0.1 8000`.

## Deploying

Cloudflare Pages, production branch `main`, no framework:

- Build command: `site/check`. Without it nothing holds back an unfinished page.
- Output folder: `site/public`.
- No environment variables, no secrets, no Functions.
- Leave off everything that puts scripts into pages: Web Analytics, Rocket Loader, Email Address Obfuscation. The headers would block them anyway.

`site/check` fails while one of these is true. `site/check --preview`, for CI and previews, only lists the first two and asks neither Discord nor GitHub.

1. A "Draft, not approved" label is left. Remove the two labels in `index.html` once the operator approves the rules and the privacy text, not before.
2. A value marked `TO FILL IN` is left.
3. The Discord invite does not lead to a server named AethyrWatch. An invite that nobody holds can be taken by somebody else, so it asks Discord every time. Without an answer it fails too: run the deploy again.
4. A stranger cannot open the source code, because the repository is still private. The licence wants it open before players can connect.

It also fails, always, on inline styles or scripts, on files from other hosts, on dead links within the site, on a missing disclaimer, on weak headers, and when the colours differ from `brand/tokens.css`.

## Live status

The page reads `status-url` (a `<meta>` in `index.html`) every minute: the panel's answer for one server, `/api/public/status/<name>`. The address without a name lists all servers; the page would show the first.

    {"name": "Chicago", "live": true, "players": 0, "matches": 0, "version": "v1.0.8", "updated": "2026-01-01T00:00:00Z"}

The panel has to allow the origin `https://aethyrwatch.gg` (its `SITE_ORIGIN`). When the address moves to another host, change `connect-src` in `_headers` too; `check` compares them.

The page is complete without an answer. After 8 seconds, or on any error, it says "Status unknown" and shows dashes: never an old number, never a sample.

## Search engines

The server is invite-only, so `robots.txt` asks all crawlers to stay away, except those that make link previews, and every answer says `noindex`. That is a request, not a lock.
