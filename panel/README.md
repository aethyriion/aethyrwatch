# Panel

The staff's website: what each game server does, the players and matches on it, updates, backups, settings and the audit log.

<p align="center"><img src="../docs/images/panel-overview.png" alt="The panel's overview: one server with its players, matches and version" width="760"></p>

A Go program that serves a SvelteKit site from the same file, with PostgreSQL behind it. The agents connect to it; it connects to no game server (`agent/PROTOCOL.md`).

## Try it

```
./dev.sh
```

Open <http://127.0.0.1:8080> and choose `mira` (admin) or `ivo` (moderator). It needs Docker, Go and npm. The servers and the sign-in are pretended. `curl -X POST http://127.0.0.1:8081/scene/<name>` changes what happens: `fresh`, `launcher`, `blocked`, `busy`, `stuck`, `unwell`, `no-invite`, `private`, `old-backup`, `offline`, `newer`, `three`.

This mode is only in a program built with `-tags dev`, which listens on 127.0.0.1 alone and refuses any other database. The image is built without it.

## Test it

| | |
|---|---|
| `./test.sh` | Go, with a PostgreSQL and an S3 store of its own, and the real program from `../agent` (`-short` leaves that one out) |
| `./test-authentik.sh` | the sign-in with a real Authentik and the blueprints in `../cluster/authentik`: about 4 minutes, in a network with no way out |
| `cd ui && npm run check && npm run lint && npm test` | the site |
| `./screens.sh <folder>` | every screen and the main flows in headless Chromium, with pictures: about 2 minutes (`CHROMIUM` names the browser) |

## Settings

Environment variables. Each can also be a file: `NAME_FILE` holds the path. A secret is never printed.

| Name | |
|---|---|
| `PANEL_URL` | the panel's own address, `https://…`; the sign-in returns to `<PANEL_URL>/auth/callback` |
| `SITE_ORIGIN` | the public page, the only other site that may read the status |
| `DATABASE_URL` | secret. PostgreSQL; the tables are made at the start |
| `AUDIT_KEY` | secret, 32 characters or more. **Never change it:** the audit log is checked with it |
| `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` | the client in Authentik; the last one is secret |
| `BACKUP_ENDPOINT`, `BACKUP_BUCKET`, `BACKUP_ACCESS_KEY_ID`, `BACKUP_SECRET_ACCESS_KEY` | where backups go, all four or none; the last one is secret. The key needs to read and write objects |
| `IMAGE_REPOSITORY` | the game server's image; `ghcr.io/aethyriion/aethyrwatch-server` |
| `SOURCE_REPOSITORY` | the public GitHub repository, `owner/name`, whose pull request from `import/openwatch` has a new OpenWatch version. Asked every 15 minutes without a sign-in, for the metrics only. Empty: not asked |
| `REGISTRY_USERNAME`, `REGISTRY_TOKEN` | both, and only for a private image: a GitHub user and a classic token of theirs with nothing but `read:packages`; the token is secret. It goes to ghcr.io's token address alone. A page tells admins when the registry refuses |
| `CLIENT_IP_HEADER` | the header with the visitor's address. Only when nobody can reach the port except the proxy that sets it |
| `TIMEZONE` | when "today" begins for "refused matches, today"; `UTC` |
| `LISTEN`, `METRICS_LISTEN` | `:8080` and `:9090` |

Port 8080 has the site, the API and the agents. Port 9090 has `/healthz`, `/readyz` and `/metrics`, and must not be public. Run **one** copy: the agents' connections are in its memory.

## Who may do what

`internal/web` decides, for every request; the agent decides again. Moderators see servers, players, matches and accounts, and kick, silence, suspend, ban and end matches. They also message one player, give them a letter of the game, end who they avoid as teammates, see why somebody looks like a cheater, and see who plays what in a match. Everything else is for admins.

**Game** is a button on a server's page, and counts for that server alone. Its pages are for admins: how many players start a match, the maps of each queue, the Arcade, the season, XP, loot boxes and reward codes, and a list of all that differs from a fresh server. They need agent 0.4.0. With an older one the panel says so and sends nothing. Single items, hero challenges and starting a map for one player need it too. The match tools too: bots, other heroes, moving and healing players, and the time left. OpenWatch has them for tests, so the page warns before it shows them.

**Game, Advanced** has the switches that are safe to offer, and sets the level or rank of every account. That overwrites the old values: the admin types the server's name, the panel makes a backup first, and the agent refuses without one from the last 15 minutes. The switches that are left out are in `../agent/README.md`, with the reason.

The number of players counts everybody in the match, not each team: 2 is one against one, and 0 means full teams.

A sign-in lasts 12 hours at most, or 2 without use, and never longer than Authentik's access token (`access_token_validity` of the provider; with less than `hours=12`, people sign in again that much earlier).

**A change of somebody's groups counts within 5 minutes.** While a session is used, and an open page uses it, the panel asks Authentik's userinfo address at most every 5 minutes who the person is. Another role counts at once and loads the open pages again. Somebody in neither group, a disabled user, and a person whose session in Authentik was ended are signed out, and their live stream closes. To end somebody's sessions at once, end them in Authentik: it tells the panel at `POST /auth/backchannel-logout` (the provider's `logout_uri`).

**When Authentik does not answer, a session goes on for 30 minutes after Authentik last confirmed it, and is then refused.** This is a choice: staff must be able to act during a short outage, for which somebody removed in that time keeps the access up to 30 minutes longer. When Authentik is back, a session that is not over goes on, with the groups as they are then.

There is no refresh token. The access token, which can only read the person's own profile, is in the database encrypted with a key made from the session's cookie; the database has only a hash of that cookie, so the token cannot be read without the person's browser.

The invite code is only in the answer to an admin's "Reveal", which is written in the audit log first.

Two accounts can have names that differ only in capitals. The game server keeps a password for each and takes them for one player. The list shows them together, every action goes to the exact name that was chosen, and the page says which ones count for the player all the same.

## Servers, their IDs and their settings

A server has three names:

| | | |
|---|---|---|
| ID | 12 random characters | in the panel's addresses and its API: `/servers/<id>`, `/api/servers/<id>/…`. It never changes |
| Name in OTF | such as `chicago` | what the agent signs in with. The backups, the metrics, the audit log and the public status go by it, so it never changes either |
| Name that people see | such as "Chicago" | an admin can change it at any time. Two servers may have the same one |

**Every setting belongs to one server**: the server's page, "Settings" and "Game" (`/servers/<id>/settings`, `/servers/<id>/game`). Settings has the invite code, the sign-in limit, the matches per core, the event, announcements, chat words, the name that people see, the public page and the agent's token. "Add a server" is on the page Servers, and so are the servers that are not connected yet.

**A test server** comes and goes (`../infra/servers/README.md`, "A test server for a few hours"). An admin ticks it when adding the server, or changes it in its settings. Such a server has no metrics and so sets off no alert, its players get no history, no update is offered, and it leaves the list ten minutes after its last answer. Everything else works as on a real one.

"Reveal" needs agent 0.4.1. OpenWatch says only that there is an invite code, and older agents pass that on. With one of those, replace the code to have one that you know.

## What an agent may use

Whoever takes over a game server has its token. So each server has a limit for everything that an agent makes the panel keep or pay for, far above what a healthy one needs (`internal/hub/use.go`): messages and bytes, operations, entries in the audit log, uploads of backups (4 new files at once and one more every 6 hours, 512 MiB each), and images to look up. Past a limit the agent waits or is refused, and the other servers notice nothing. A backup or an update that an admin starts always has room for its own file. Of each server the panel keeps the newest 20 operations.

## When an update and the rollback both failed

The server's page says so until it runs a healthy version again, also after another try that failed. "Go back to the previous version" asks the agent for the version from before the update, with its accounts. A newest version that failed there is named and not offered; one that was published after it is.

## The audit log

Besides every change it has each sign-in, each refused one (of people who have an Authentik account and are in neither group; at most 20 at once and one more every 30 minutes), and each look at a server's log. An entry has the person's ID in Authentik beside the name, because a name can change.

Each entry is signed together with the one before it (HMAC-SHA-256 with `AUDIT_KEY`), and a trigger refuses changes. "Check for tampering" goes through all of them: it notices an entry that was changed, removed or added by someone with the database but without the key. It cannot notice that the newest entries were cut off while the panel was stopped, so the end is also in the panel's own log at each start.

## The public status

It shows only the servers that an admin put there: the server's Settings, "This server", "Show". A new server is not public. For any other name the answer is 404, as if there were no such server.

`GET /api/public/status` gives `{"servers": […]}`, and `GET /api/public/status/<server>` one of them:

```json
{"name": "Chicago", "live": true, "players": 37, "matches": 4, "version": "v1.0.8", "updated": "2026-12-31T12:00:00Z"}
```

`players` and `matches` are null when the server does not answer. `updated` is the last update made from the panel, or null.
