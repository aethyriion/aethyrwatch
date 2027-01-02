# Agent protocol, version 1

The agent opens one WebSocket to the panel and keeps it open. The panel never connects to a game server, and the agent listens on no port. This file is what the panel's backend implements; `internal/panel` is the agent's side.

```mermaid
sequenceDiagram
    participant A as Agent
    participant P as Panel
    A->>P: connect (one token per server)
    A->>P: hello: version, actions
    loop every 10 s
        A->>P: status
    end
    P->>A: request: action, staff member, expiry
    A->>A: check the role and the arguments
    A->>P: response
    A->>P: upload_request (a backup)
    P->>A: upload_ticket (presigned address)
```

[Connection](#connection) · [Messages](#messages) · [Requests](#requests) · [Status](#status) · [Images](#images-how-an-update-appears) · [Versions](#versions-the-server-must-not-go-ahead-of-the-launcher) · [Operations](#operations) · [Backups](#backups)

## Connection

`GET wss://panel.aethyrwatch.gg/api/agent/v1/connect` with

| Header | Value |
|---|---|
| `Authorization` | `Bearer <token>`, one token per server, at least 32 characters |
| `X-Aethyrwatch-Server` | the server's name, such as `chicago` |

The panel must:

- store only a SHA-256 of each token, compare in constant time, and answer 401 when the token is not *this* server's;
- check the token on this path itself. Authentik does not stand in front of it;
- answer 101 directly: the agent follows no redirect, so its token goes nowhere else;
- keep one connection per server. A new one with a valid token replaces the old one;
- never log the `Authorization` header.

The agent pings every 25 s and reconnects after 1 to 60 s with a random part. Messages to the agent are at most 256 KiB, messages from it at most 8 MiB plus the frame.

## Messages

Every message is one text frame: `{"type": "...", "id": "...", "data": {...}}`. Both sides ignore types they do not know, so a type can be added without a new protocol number.

| Type | From | `id` | `data` |
|---|---|---|---|
| `hello` | agent | – | first message: `protocol`, `server`, `agent` (version), `actions`, `acts` (`moderator` and `admin` lists) |
| `status` | agent | – | every 10 s, see below |
| `operation` | agent | – | an operation record, at each step |
| `upload_request` | agent | the backup's file name | `name`, `size`, `sha256`, `created` |
| `response` | agent | the request's | `ok`, then `result` or `error`; `sensitive` when true |
| `request` | panel | unique, never used again | see below |
| `upload_ticket` | panel | the same file name | `url` and `headers`, or `error`, with `stored` when the file is there already (see "Backups") |

When the panel does not know the `protocol` number in `hello`, it shows the server as "agent too new" and sends no requests.

## Requests

```json
{"type": "request", "id": "01JF…", "data": {
  "action": "act",
  "actor": {"name": "mira", "role": "admin"},
  "expires": "2026-12-31T18:00:30Z",
  "args": {"act": "account.kick", "args": {"name": "Alpha"}}}}
```

- `actor.name` is the signed-in staff member and `actor.role` is `admin` or `moderator`, from the Authentik groups `admins` and `moderators`. The panel checks the role, and the agent checks it again: a fault in one of them is not enough.
- `expires` is at most 5 minutes ahead; 30 s is a good value. The agent refuses a late request and one whose `id` it has seen, so a held-up "restart" cannot run an hour later. It remembers ids until it restarts.
- At most 8 requests run at once; more are answered "the agent is busy".
- When the connection breaks, a request that began still runs and its response is lost. **The panel must not send it again by itself.** It shows "unknown result" and reads the state again.

| Action | Role | `args` | Result |
|---|---|---|---|
| `act` | per act | `act`, `args` (all strings) | what OpenWatch answers, redacted. Since 0.4.0 `log.tail` comes without the lines that tell who wrote, whispered or talked to whom, so there may be fewer than `limit` |
| `secrets.read` | admin | – | the secret switches that are set, by name; `sensitive: true`. OpenWatch's own acts say `<set>` in place of the sign-up code. Since 0.4.1 the agent takes the code from the file in which the server keeps its settings, `config/local/operator.json`, and answers with an error when it cannot; before, it passed on `<set>` |
| `account.create` | admin | `name`, `password` | `account` |
| `account.password` | admin | `name`, `password` | `account` |
| `account.rank` | admin | `name` | `season` and `ratings`, the SR by queue (`tank`, `damage`, `support`, `open`), from the saved profile, because no act tells them. Empty without one. Since 0.2.0 |
| `players.stats` | admin | – | `players`: for every saved profile `account`, `shown`, `level`, `experience`, `credits`, `comp_points`, `league_tokens`, `season`, by queue `ratings`, `season_high`, `matches`, `wins` and `skill` (the hidden rating), `endorsement_score`, `achievements` (how many) and `last_online`. `unread`: how many profiles could not be read; unless it is 0, nobody who is missing may be taken for deleted. Since 0.3.0 |
| `server.restart` | admin | `now` (true: do not wait for matches) | the operation record |
| `server.update` | admin | `digest` (`sha256:…` of the server image) | the operation record |
| `operation.cancel` | admin | – | – (only while it waits for matches) |
| `backup` | admin | – | the backup's `name`, `size`, `sha256`, `created` |

The acts that change what a player has (`account.balance`, `account.sr`, `account.border`, `account.give`, `account.take`) and `heroes` are on the agent's list since 0.2.0. The panel looks in `hello` whether they are there.

There is no action that runs a command, and unknown arguments are an error. The acts and their roles are in `internal/policy`; `docs/ADMIN-PROTOCOL.md` of the server describes them. `setting.set` takes only `OW174_SIGNUP_CODE`, `OW174_CHAT_BLOCK`, `OW174_CHAT_STAR` and `OW174_MATCHES_PER_CORE`.

Since 0.4.0 the list also has the acts for the Play menu, the Arcade, the season, reward codes, the economy, single items, and the tools in a running match. An older agent refuses them, so look in `hello` first. Four rules come with them:

- `setting.set` takes eleven more switches, each with fixed values (`settable` in `internal/policy`). An empty value is the default.
- `match.set` with `card` needs `fill`, `on` or `off`. The server would turn the rule off without a word.
- `level.all` and `sr.all` change every account for good. They are refused while an operation runs, and unless this machine made a backup in the last 15 minutes: send `backup` first.
- `economy.set` holds until the server restarts.

### What the panel must keep secret

- Passwords: only in the request. Not in logs, traces, the audit table or an error page.
- `sensitive` results and the value of `setting.set OW174_SIGNUP_CODE`: shown once to the admin who asked, with `Cache-Control: no-store`; never stored or logged.
- After the act `account.delete` the agent also erases the profile that the server only sets aside, before it answers. The text of the result still names that file. While an operation runs the act is refused.
- `OW174_SIGNUP_CODE`, `OW174_SIGNON_RELAYS` and `OW174_GAME_RELAYS` arrive as `[redacted]` everywhere else. An empty value stays empty, which means "not set": for the sign-up code, that **sign-ups are closed**. The server then refuses every new account (`server/internal/signon/signup.go`, `code == ""`: "sign-ups are closed"), and only `account.create` makes one. Clearing the code is how an admin closes sign-ups; with a code set, everybody who knows it can make accounts.

## Status

```json
{"time": "…",
 "server": {"up": true, "error": "", "image": "ghcr.io/…@sha256:…", "started": "…",
            "release": "v1.0.8", "commit": "…", "protocol": 1,
            "players": 12, "matches": 1, "in_matches": 11, "searching": 0, "signed_in": 14, "waiting": 0, "login_limit": 0},
 "ticks_total": 100000, "ticks_skipped_total": 3, "matches_refused_total": 0,
 "host": {"cpus": 8, "cpu_percent": 22.5, "steal_percent": 0.1, "load1": 1.9,
          "memory_total_bytes": 0, "memory_available_bytes": 0, "server_memory_bytes": 0,
          "disk_total_bytes": 0, "disk_free_bytes": 0},
 "backup": {"made": "…", "stored": "…", "stored_age_seconds": 3600, "size_bytes": 48213},
 "operation": null, "last_operation": null}
```

- `release`, `commit` and `protocol` are what the sign-in port tells every launcher; see "Versions" below. `commit` is the hash of the tree of `server/`, the same as in the image's label.
- Optional, and missing from older agents: `server.in_matches`, the players in matches (`players` also counts those in the lobby), which is missing too when the server does not answer; and `backup.size_bytes`, the size of the backup of `backup.made`. Show nothing for a missing one, not 0.
- `login_limit` 0 means no limit. During an operation it is 1, because 0 cannot block; `operation.limit` has the operator's own value.
- The three `_total` fields are counters since the agent started, taken from the server's log. They go back to 0 when it restarts, as Prometheus counters may.
- `backup.stored` is the newest backup in the bucket, `backup.made` the newest on the server's volume. Alert on `stored_age_seconds` over 36 h, and on null.
- A server is offline when no status came for 30 s.

### Metrics

The panel offers these on `GET /metrics` at port **9090**, which the tunnel does not route; its site and API are on port **8080**. VictoriaMetrics scrapes 9090, so a game server needs no route to the metrics store. All gauges have the label `server`; a server without a status for 30 s gives only `aethyrwatch_agent_connected 0`.

`aethyrwatch_agent_connected`, `aethyrwatch_server_up`, `aethyrwatch_players`, `aethyrwatch_matches`, `aethyrwatch_searching`, `aethyrwatch_players_in_matches`, `aethyrwatch_signed_in`, `aethyrwatch_waiting`, `aethyrwatch_login_limit`, `aethyrwatch_ticks_total`, `aethyrwatch_ticks_skipped_total`, `aethyrwatch_matches_refused_total`, `aethyrwatch_host_cpu_percent`, `aethyrwatch_host_steal_percent`, `aethyrwatch_host_load1`, `aethyrwatch_host_memory_total_bytes`, `aethyrwatch_host_memory_available_bytes`, `aethyrwatch_server_memory_bytes`, `aethyrwatch_disk_total_bytes`, `aethyrwatch_disk_free_bytes`, `aethyrwatch_backup_stored_age_seconds`, `aethyrwatch_operation_running`, and `aethyrwatch_server_info{release,commit} 1`. `aethyrwatch_update_ready{release,image,running} 1` is there while the panel offers a server an update, and `aethyrwatch_import_open{release} 1`, without `server`, while a pull request with a new OpenWatch version is open.

### Figures for the metrics store

These do not go through the panel. Every 15 s the agent writes them to a file (`metrics` in `agent.json`; empty: none), in Prometheus' text format, and Alloy on the same machine reads it. They come from two places:

- **Go's profiler in OpenWatch** (`profiler` in `agent.json`, `OW_PPROF` in the server): the runtime's `go_…` figures with `process="openwatch"`. The agent's own have `process="agent"`. `aethyrwatch_profiler_up` says whether the profiler answered.
- **OpenWatch's log**, which has two lines with timings every 10 s while matches run: `aethyrwatch_tick_seconds`, `aethyrwatch_tick_late_seconds`, `aethyrwatch_datagram_wait_seconds`, `aethyrwatch_thread_wait_seconds` (each by `quantile`; 1 is the slowest), `aethyrwatch_gc_cores` and others. Without matches they are left out, so a graph has a gap and not an old value.

## Images: how an update appears

Merging to `main` publishes `ghcr.io/aethyriion/aethyrwatch-server` (linux/amd64, one manifest without an index), signs it, and then moves its tag `current`. Nothing calls the panel. It needs a credential only for a private package (`REGISTRY_USERNAME`, `REGISTRY_TOKEN`):

1. Every 5 minutes, get a pull token from `https://ghcr.io/token?scope=repository:aethyriion/aethyrwatch-server:pull`, then `HEAD /v2/aethyriion/aethyrwatch-server/manifests/current` with `Accept: application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json`. The header `Docker-Content-Digest` is the image's digest.
2. A new digest: read the manifest, then the blob `config.digest` in it, and there `config.Labels["gg.aethyrwatch.release"]`. Keep the label by digest: a digest never changes what it means.
3. A server whose `server.image` ends in another digest shows **Update ready**. Read the label of its running digest the same way; that is "old" below.
4. `server.update` sends the digest the admin saw, never the tag.

The label is JSON, made by `scripts/release label` from what `scripts/import-openwatch` recorded:

```json
{"schema": 1,
 "version": "v1.1.0", "commit": "<40 hex>", "from": "v1.0.8",
 "changes": [{"key": "sign_in", "what": "Sign-in protocol (OWS3)", "result": "changed", "detail": "protocol: 1 -> 2"}],
 "sign_in": {"magic": "OWS3", "protocol": 2, "kinds": {"kindSignIn": 1}, "code": "<hash of internal/signon>"},
 "pack": {"sha256": "<64 hex or null>", "ready": true, "problem": null, "needs": {"format": 1, "build": 104319}}}
```

| Field | Meaning in the dialog |
|---|---|
| `version`, `commit` | the new version. `commit` is the hash of the tree of `server/`, which names the import exactly. The old one is the running image's `version`. Null means "could not tell" |
| `from`, `changes` | what the import from `from` to `version` changed: only entries that are `changed` or `unknown` ("could not tell"); an empty list means that nothing on the list below changed. `key` is one of `sign_in`, `pack`, `profile`, `build`, `acts`, `ports`, `switches`, `texts`, `licence`, `dockerfile`; show `what` and `detail` as text, never as HTML. When the running version is not `from`, say that versions in between are not listed. When both images have the same `version`, only our own packaging changed: show no list |
| `pack.ready` | false: **blocked**, "needs a new data pack first", with `pack.problem` as the reason and no Update button. The agent refuses such an image too |
| `pack.sha256` | the data pack this version runs with. Another one than the running image's means that the server downloads it (about 700 MB) before anything else happens |
| `sign_in` | whether players need a new launcher, below |

`pack.needs` is for the agent. Fields may be added; `schema` changes only when one changes its meaning. An image with no label, or with another `schema`, cannot be installed from the panel.

**Do players need a new launcher?** Compare `sign_in` of the running and the new image:

- `magic`, `protocol` or `kinds` differ, or one of them is null: **"Players need a new launcher"**, as a warning the admin must tick. An added kind can be harmless, but the panel cannot tell.
- only `code` differs: "The sign-in code changed: try it with the current launcher first."
- all the same, but the major or minor of `version` differs: "Players' launchers will show a version warning."

The order the agent works in: check the image's signature, pull the image, read the label, compare the version with the running one, download the pack when it is not on the machine, compare the pack with `needs`, back up. Only then does it block sign-ins. A pack that does not fit ends the operation with "nothing was changed: …".

**The signature.** The agent fetches an image only when one of the keys it was installed with signed `repository@sha256:…` (Ed25519). The workflow `images` does that for what it built from `main`, and publishes the signature as the label of a tiny image with the tag `sig-<the digest's hex>`. So whoever can write packages, or has taken over the panel, can choose among the versions that we published, and nothing else. Since 0.4.0 this holds for an image that is on the machine already, too: the agent keeps a list of those it checked.

**No older version.** The agent refuses an image whose `version` in the label is lower than that of the server's image, or when one of the two does not say a version such as `v1.0.8`. The signature covers the label, because it covers the digest, and docker checks what it downloads against that. The one exception is the previous version after a failed rollback ("Operations"). An earlier build of the *same* version is not refused.

## Versions: the server must not go ahead of the launcher

Players use the stock OpenWatch launcher, and nothing here can update it. Its authenticated sign-in protocol (OWS3) must be the server's too (`server/CONNECT.md`). What the source exposes today:

- **Server:** the sign-in port answers anyone, before a sign-in, with `{"version", "commit", "protocol", "lobby_port"}` ("OWS3" kind 10, `server/internal/signon/server_info.go`). The agent reads it from its own server into `release`, `commit` and `protocol`. `protocol` is `signon.CurrentServerProtocol`, 1 in v1.0.8.
- **Image:** its label has the same release and the numbers of the sign-in protocol, so the panel compares *before* an update.
- **Launcher:** shows its version at the bottom of its window. It warns the player when the server's major or minor version is newer or older than its own; a different patch number is fine to it. A changed OWS3 is not a warning: the sign-in fails.
- **No act or status tells which launcher versions the players have.** The panel cannot know; a person has to.

So when the comparison in "Images" says that players need a new launcher, the admin confirms that the stock launcher of that version is out and that players were told. A patch update still gets one test sign-in with the current stock launcher, because upstream promises nothing about patches.

## Operations

A record: `id`, `kind` (`update`, `restart`, or `first_start`: a new machine that has no container yet; it retries until it works and `detail` says why it waits), `actor`, `phase`, `old_image`, `new_image`, `began`, `ended`, `limit_saved`, `limit`, `ok`, `detail`. One operation runs at a time.

```mermaid
stateDiagram-v2
    [*] --> preparing
    preparing --> draining
    draining --> stopping
    stopping --> swapping
    swapping --> restoring: healthy
    swapping --> rolling_back: not healthy
    rolling_back --> restoring
    restoring --> finished
    preparing --> finished: refused
    draining --> restoring: cancelled
    finished --> [*]
```

| Phase | What happens | If the agent dies here, its next start |
|---|---|---|
| `preparing` | pull the image, check its data pack (download it when it is not there), make a backup and store it | ends the operation; the server was not touched |
| `draining` | limit 1, notices, wait up to 20 min for matches with players | gives the limit back |
| `stopping` | stop the server, make the plain rollback copy | starts the old version, gives the limit back |
| `swapping` | start the new version, health check | checks it: keeps it when healthy, else rolls back |
| `rolling_back` | put the state and the old version back | does it again from the start |
| `restoring` | give the limit back | goes on until the server takes it |
| `finished` | – | – |

`ok` is true only when the new version stayed. A `detail` that begins with `rolled back` means that the old one runs.

**When the rollback fails too**, the operation ends with `ok: false`, `rollback_failed: true` (left out otherwise; older agents don't send it) and a `detail` that says so. The agent then starts nothing by itself, also after a restart of its own or of the machine, keeps the copy from before the update, and refuses backups and restarts. Show such a server as needing a person, as long as `last_operation` has `rollback_failed: true` and not `repaired: true`. There are three ways out:

- **Back to the previous version:** `server.update` with the digest in `last_operation.old_image` (`repository@sha256:…`). That is the version the copy was made from, and it stays the same when later tries fail too. The agent puts the copy back and starts it. It is the one older version that the agent takes, and only in this state.
- **On to a fixed version:** `server.update` with the digest of `current`, as always. It also starts from the copy.
- **A repair by hand** (`agent/README.md`, "When a rollback failed"). Once the server has passed the same health check as a new version, the agent sets `last_operation.repaired: true`, gives the limit back and lets go of the copy. An answer alone is not enough, so `server.up` can be true for a minute before that.

While an operation runs, `login.set`, `backup` and other operations are refused. The game's own admins are never held back by the limit, and an empty server still lets one player in.

## Backups

A backup has the accounts (names, password verifiers, bans), profiles, settings, barred addresses and the audit log. It has no replays, logs, input recordings, telemetry, integrity or player reports, no live sessions, no recent sign-in addresses and nothing of accounts deleted before (`internal/backup/files.go`, `deleted.go`).

The agent encrypts with age to a public key; the private key is on no server. To store one:

1. The agent sends `upload_request`.
2. The panel checks that `name` is `<server>-<YYYYMMDDTHHMMSSZ>.tar.gz.age` **for the server this connection belongs to**, and that no object of that name exists. It answers with a presigned R2 `PUT` for `servers/<server>/<name>`, valid for 1 hour.
3. The agent uploads and marks the backup as stored when R2 answers 2xx. It takes only `https` addresses under its configured host.

**When the object exists already**, the panel answers with `error`, and with `stored`: the SHA-256 of that object. The agent may have died after an upload and before it noted it, or lost R2's answer. When `stored` is the file's own SHA-256, the agent notes the backup as stored; otherwise it reports an error, and nothing is overwritten. Without `stored` the retry is refused, and the next daily backup is the first to count again. The panel can know the hash by putting `x-amz-meta-sha256` with the request's `sha256` into the signed `headers` of the ticket, which the agent sends as they are, and reading it back with the `HEAD` it makes anyway. An object without that header gets no `stored`.

The name counts in seconds. The agent never gives two of its backups the same name: a second one within a second is named for the next free second.

So a game server holds no R2 key: whoever takes it over can neither read, replace nor delete older backups.
