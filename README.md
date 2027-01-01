# AethyrWatch

Everything that runs [aethyrwatch.gg](https://aethyrwatch.gg): OpenWatch game servers on Vultr, and what is needed to look after them.

Players use the **stock OpenWatch launcher**: they add the server by its address, `play.aethyrwatch.gg`, and make an account with the invite code. There is no launcher of our own.

AethyrWatch is an independent community project. Blizzard Entertainment and the OpenWatch Team do not sponsor or endorse it. This repository has no game client files, artwork, audio or maps. `server/` contains identifiers, message layouts and numeric data that upstream derived from the game.

## What is where

| Folder | |
|---|---|
| `server/` | The source of OpenWatch, **unmodified**. `release/import.json` says which version. CI fails if a file in it differs. |
| `agent/` | The program beside each game server: updates, backups, moderation, metrics |
| `panel/` | The staff's website |
| `site/` | The public page |
| `brand/`, `authentik-theme/` | The looks |
| `cluster/` | What runs in Kubernetes: sign-in, database, OTF, metrics, the tunnel |
| `infra/` | Terraform: the cluster and Cloudflare (`bootstrap/`), the game servers (`servers/`) |
| `image/`, `release/`, `scripts/` | The server's image, and the way of a new OpenWatch version from a zip file to the panel's Update button |

```
players ── TCP/UDP ──► game server (Vultr VM: OpenWatch + agent) ── WebSocket, outwards ──┐
staff ── HTTPS ──► Cloudflare Tunnel ──► cluster (one node): panel ◄──────────────────────┘
                                                  Authentik, OTF, Grafana, PostgreSQL
backups (encrypted) and the data pack ──► Cloudflare R2, private
```

The game servers do not need the cluster: when it is down, people go on playing.

## Set it up

`infra/bootstrap/README.md` goes from nothing to a running platform, with every key and what it may do. It costs about $172 a month.

## Work on it

`CLAUDE.md` has the rules and the common tasks, for people too. `git config core.hooksPath scripts/hooks` switches on the check that keeps game data and secrets out of commits, and `scripts/validate` runs what CI runs on the infrastructure.

## Licence

Everything here is under the OpenWatch Snapshot License, `LicenseRef-OpenWatch-Snapshot-1.0`: source-available and non-commercial.

- `server/` is the work of the OpenWatch Team and contributors: `server/LICENSE` and `server/NOTICE`.
- The rest is ours, Copyright (C) 2026 AethyrWatch, under the same text: `LICENSE` and `NOTICE`.
- Fonts and the libraries in our programs keep their own licences: beside the fonts, and in `/licenses` of each image.

The licence asks everyone who runs a server to give its players the exact source of it, so each image names the commit here that it was built from, and the server shows that address.

`CONTRIBUTING.md` is for those who want to help, `SECURITY.md` for those who found a hole.
