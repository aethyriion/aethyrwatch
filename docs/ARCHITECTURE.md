# Architecture

AethyrWatch has two halves that can live without each other: **game servers**, which players connect to, and a small **cluster**, which staff use to look after them.

- [The parts](#the-parts)
- [How an update works](#how-an-update-works)
- [From an OpenWatch release to the Update button](#from-an-openwatch-release-to-the-update-button)
- [Who trusts whom](#who-trusts-whom)
- [When something fails](#when-something-fails)
- [Design decisions](#design-decisions)

## The parts

```mermaid
flowchart TB
    players([Players]) -- "TCP / UDP" --> ow
    staff([Staff]) -- HTTPS --> cf[Cloudflare]

    subgraph vm["Game server (Vultr VM)"]
        ow["OpenWatch<br><i>container</i>"]
        ag["Agent<br><i>systemd service</i>"]
        al["Alloy<br><i>metrics, logs</i>"]
        vol[("Volume:<br>accounts, settings")]
        ag --> ow
        ow --- vol
        al -.-> ow
    end

    subgraph cl["Cluster (one Kubernetes node)"]
        tun[cloudflared]
        pa[Panel]
        au[Authentik]
        ot[OTF]
        mo["VictoriaMetrics · Loki<br>Pyroscope · Grafana"]
        pg[(PostgreSQL)]
        fx[Flux]
        tun --> pa & au & ot & mo
        pa & au & ot --> pg
    end

    cf --> tun
    ag == WebSocket ==> cf
    al -- "write-only token" --> cf
    ag -- "encrypted backups" --> r2[(R2)]
    pg -- "encrypted copies" --> r2
    gh[GitHub main] --> fx & ot
    ot -- Terraform --> vm
```

| Part | Job |
|---|---|
| **OpenWatch** | The game server itself, unmodified. It runs in a container on a VM of its own. |
| **Agent** | Updates, restarts, backups and moderation on that VM. It opens a connection to the panel and listens on no port. |
| **Panel** | The staff's website. It checks each person's rights, writes the audit log and sends requests to the agents. |
| **Authentik** | Sign-in with a second factor for the panel, OTF and Grafana. |
| **OTF** | Plans and applies the Terraform for the game servers. A person approves each plan. |
| **Flux** | Applies `cluster/` from `main`. |
| **Cloudflare** | DNS, the tunnel into the cluster, and R2 for backups, Terraform state and the data pack. |

## How an update works

An update never starts by itself. An admin clicks **Update**, and the agent does the rest. Each step is written to a journal first, so an agent that stops halfway finishes or undoes the update when it starts again.

```mermaid
sequenceDiagram
    actor Admin
    participant Panel
    participant Agent
    participant Registry
    participant Server as OpenWatch

    Admin->>Panel: Update
    Panel->>Agent: server.update (digest)
    Agent->>Registry: signature, image, data pack
    Agent->>Agent: check the signature, the version and the pack
    Agent->>Agent: back up
    Note over Agent,Server: Nothing was touched until here
    Agent->>Server: block new sign-ins, announce the update
    Agent->>Server: wait for matches to end (20 minutes at most)
    Agent->>Server: stop, copy the state, start the new version
    Agent->>Server: health check
    alt healthy
        Agent->>Server: allow sign-ins again
        Agent-->>Panel: updated
    else not healthy
        Agent->>Server: put back the old version and its state
        Agent-->>Panel: rolled back, with the reason
    end
```

[The protocol](../agent/PROTOCOL.md#operations) has every phase, and what happens if even the rollback fails.

## From an OpenWatch release to the Update button

`server/` is a byte-for-byte copy of an OpenWatch release. Only a script replaces it, and CI fails if a single file differs.

```mermaid
flowchart LR
    rad["OpenWatch on Radicle<br>signed versions"] -- every 3 hours --> imp["scripts/import-openwatch<br>checks, compares, lists changes"]
    imp --> pr[Pull request]
    pr --> ci["CI: tests,<br>image build"]
    ci --> main[main]
    main --> img["Image, signed<br>with Ed25519"]
    img --> ghcr[(ghcr.io)]
    ghcr --> ready["Panel:<br>Update ready"]
```

The image carries a label that says what changed since the last version: the sign-in protocol, ports, admin commands and the data pack it needs. The panel shows this before an admin decides.

## Who trusts whom

Every part is built on the assumption that its neighbour may be taken over one day.

| If somebody controls… | They can | They cannot |
|---|---|---|
| a **game server** | disturb that server and its players | read or delete its backups, reach other servers, or fill the panel's database or memory: every server has limits |
| the **panel** | do what the agent's fixed list allows | run commands on a game server, install an unsigned image or an older version, or read backups |
| the **container registry** | offer the images that we signed | make an agent install anything else |
| **a pull request** | run CI without secrets, after a maintainer's approval | reach a secret, start a Terraform plan or publish anything |
| **`main`** | everything | – |

The last row is why `main` only changes through reviewed pull requests.

- **The agent has no shell.** It accepts a fixed list of actions, checks the staff member's role again, and refuses unknown arguments.
- **Secrets are in this repository, encrypted** with [SOPS](https://getsops.io) to a post-quantum [age](https://age-encryption.org) key. [Cluster: Secrets](../cluster/README.md#secrets) explains why, and what to do if the key leaks.
- **Nothing in the cluster listens to the internet.** Web traffic arrives through Cloudflare Tunnel, and network policies deny what is not listed.

## When something fails

| Down | What still works | What waits |
|---|---|---|
| The cluster | Matches, sign-ins, local backups | The panel, updates, metrics, off-site backups |
| Authentik | Staff who are signed in, for 30 minutes | New staff sign-ins |
| One game server | All others | Players on that server |
| The registry | Restarts and rollbacks | Updates |

## Design decisions

Some things here look like mistakes, and are not.

- **No custom launcher.** Players have the stock one, so the server must speak its sign-in protocol. A server update never goes ahead of the launcher.
- **One node, not three.** The cluster serves a handful of staff, and the game does not depend on it. [The memory budget](../cluster/README.md#memory-budget) shows that everything fits.
- **Two ways to apply changes.** Flux handles Kubernetes automatically. Terraform for game servers goes through OTF, because a wrong plan there could delete a machine.
- **A new size is a new machine.** Accounts live on a separate volume that Terraform refuses to delete, so machines can be replaced at any time.
- **Images are signed with a key of our own.** The agent runs as root, and checking an Ed25519 signature takes a few lines. Sigstore would bring a large library and a changing trust root.
- **The server's recording of every move is off,** and the agent deletes old match files. [What the server keeps](../infra/servers/README.md#what-the-server-keeps) lists the rest.
