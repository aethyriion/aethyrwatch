<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="brand/svg/lockup.svg">
  <img src="brand/svg/lockup-on-light.svg" alt="AethyrWatch" width="420">
</picture>

**Run OpenWatch game servers like a real service.**<br>
One-click updates with rollback, encrypted backups, moderation, metrics, and the infrastructure to host it all.

[![CI](https://github.com/aethyriion/aethyrwatch/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/aethyriion/aethyrwatch/actions/workflows/ci.yml)
[![Licence: source-available](https://img.shields.io/badge/licence-OpenWatch%20Snapshot%201.0-ff3ea5)](LICENSE)
[![Go](https://img.shields.io/badge/Go-agent%20%26%20panel-00add8?logo=go&logoColor=white)](agent)
[![Svelte](https://img.shields.io/badge/SvelteKit-panel-ff3e00?logo=svelte&logoColor=white)](panel)
[![Terraform](https://img.shields.io/badge/Terraform-infrastructure-844fba?logo=terraform&logoColor=white)](infra)

[Features](#features) · [Quick start](#quick-start) · [Architecture](docs/ARCHITECTURE.md) · [Deploy](infra/bootstrap/README.md) · [Contributing](CONTRIBUTING.md)

<img src="docs/images/panel-server.png" alt="The panel's page for one game server: players, machine, version and backups" width="820">

</div>

---

[OpenWatch](server/README.md) is a community game server. AethyrWatch is what you need around it to keep one running for other people: an agent beside each server, a web panel for your staff, and Terraform and Kubernetes manifests for everything else.

Players need nothing from this project. They use the **stock OpenWatch launcher** and add the server by its address.

> [!NOTE]
> AethyrWatch is an independent community project. Blizzard Entertainment and the OpenWatch Team do not sponsor or endorse it. It contains no game client files, artwork, audio or maps, and players need their own copy of the game.

## Features

- **Updates you can trust.** Click once: the agent checks the image's signature, makes a backup, waits for matches to end, swaps the version, checks its health, and rolls back if something is wrong.
- **Moderation.** See who is online and in which match. Kick, silence, suspend or ban, with separate rights for moderators and admins.
- **Encrypted backups.** Made daily and before every update, and encrypted on the game server to a key that no server holds.
- **A tamper-evident audit log.** Every staff action is written down and chained with a keyed hash.
- **Metrics, logs and alerts.** Grafana dashboards, profiles of the game server, and a check from outside that notices when players cannot connect.
- **Safe by design.** Game servers have no SSH and no shell for the panel. The cluster listens to nothing on the internet.
- **Independent game servers.** If the cluster is down, people go on playing.

## How it fits together

```mermaid
flowchart LR
    players([Players]) -- "stock launcher" --> server
    staff([Staff]) -- HTTPS --> tunnel

    subgraph vm["Game server · one VM per region"]
        server[OpenWatch]
        agent[Agent]
        agent -- "updates, backups,<br>moderation" --> server
    end

    subgraph k8s["Kubernetes · one node"]
        tunnel[Cloudflare Tunnel] --> panel[Panel]
        panel --> db[(PostgreSQL)]
        panel -. sign-in .-> auth[Authentik]
        metrics[Grafana]
        otf[OTF]
    end

    agent == "WebSocket, outwards only" ==> tunnel
    agent -- "encrypted backups" --> r2[(Cloudflare R2)]
    otf -- Terraform --> vm
```

[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) explains the parts, how an update works step by step, and what each part trusts.

## Quick start

Try the panel on your own computer. The game servers and the sign-in are simulated, so you need no account, no game and no cloud. You need Docker, Go and npm.

```sh
git clone https://github.com/aethyriion/aethyrwatch.git
cd aethyrwatch/panel
./dev.sh
```

Open <http://127.0.0.1:8080> and choose `mira` (admin) or `ivo` (moderator).

To run the real thing, follow the **[deployment guide](infra/bootstrap/README.md)**. It goes from empty accounts to a running platform and lists every key with the rights it needs. A small setup costs about $172 a month.

## What is in this repository

| Folder | Contents | Built with |
|---|---|---|
| [`agent/`](agent) | Runs beside each game server: updates, backups, moderation, metrics | Go |
| [`panel/`](panel) | The staff's website and its API | Go, SvelteKit, PostgreSQL |
| [`cluster/`](cluster) | Sign-in, database, metrics, alerts and the tunnel | Kubernetes, Flux |
| [`infra/`](infra) | The cluster, DNS and storage ([`bootstrap`](infra/bootstrap)), and the game servers ([`servers`](infra/servers)) | Terraform |
| [`site/`](site) | The public page for players | HTML, CSS |
| [`authentik-theme/`](authentik-theme), [`brand/`](brand) | The look of the sign-in, and the logo and colours | CSS, SVG |
| [`image/`](image), [`release/`](release), [`scripts/`](scripts) | Container images and the tools that import, sign and check a version | Docker, Python |
| [`server/`](server) | The source of OpenWatch, **unmodified** | Go |

## Documentation

| If you want to… | Read |
|---|---|
| understand the design | [Architecture](docs/ARCHITECTURE.md) |
| host it yourself | [Deployment guide](infra/bootstrap/README.md), then [Game servers](infra/servers/README.md) |
| operate the cluster | [Cluster](cluster/README.md): secrets, staff accounts, restores, updates |
| talk to the agent | [Agent protocol](agent/PROTOCOL.md) |
| work on a part | the README in its folder, and [CONTRIBUTING](CONTRIBUTING.md) |

## Contributing

Bug reports, ideas and pull requests are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) explains how to set up and test each part. Please report security problems privately, as [SECURITY.md](SECURITY.md) describes.

## Licence

This project is **source-available for non-commercial use** under the [OpenWatch Snapshot License 1.0](LICENSE) (`LicenseRef-OpenWatch-Snapshot-1.0`). That is not an OSI-approved open-source licence, so please read it before you host a server. Among other things, it asks everyone who runs a public server to give players its exact source.

- `server/` is the work of the OpenWatch Team and its contributors: [`server/LICENSE`](server/LICENSE), [`server/NOTICE`](server/NOTICE).
- Everything else is Copyright (C) 2026 AethyrWatch, under the same licence: [`LICENSE`](LICENSE), [`NOTICE`](NOTICE).
- Fonts and libraries keep their own licences, beside the fonts and in `/licenses` of each image.
