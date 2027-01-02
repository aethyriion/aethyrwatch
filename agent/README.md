# Agent

A small Go program beside each game server. It connects out to the panel, listens on no port, and does only what [the protocol](PROTOCOL.md) lists: there is no shell and no free text that reaches one. It runs as root, because it steers Docker and reads files of the server's user; systemd takes away the rest (`infra/servers/modules/server/files/aethyrwatch-agent.service`).

```mermaid
flowchart LR
    panel([Panel]) <-- WebSocket --> conn[panel]
    conn --> pol{policy} -- allowed --> acts
    subgraph acts[What it can do]
        ow[openwatch:<br>admin acts]
        op[operation:<br>update, restart]
        ba[backup]
    end
    op --> host[host:<br>Docker, signature, pack]
    acts --> red[redact] --> conn
    st[status] --> conn
```

| Package | What it does |
|---|---|
| `internal/panel` | the connection, and the check of each request against the role |
| `internal/policy` | the list of OpenWatch admin acts that may pass, per role, and why the others may not. A test compares both with the server's source |
| `internal/redact` | takes the sign-up code and the relay switches out of everything but the admin-only read, and who wrote or talked to whom out of the server's log |
| `internal/openwatch` | the server's admin surface and sign-in port |
| `internal/operation` | update, restart, first start: a journal on the volume, so that a crash in the middle is finished or undone at the next start |
| `internal/backup` | encrypted backups (age), the plain copy for a rollback, the upload |
| `internal/host` | Docker, the image's label and signature, the data pack |
| `internal/upkeep` | deletes old match files; gives the server its first settings |
| `internal/status` | what the panel sees every few seconds |

## Which acts it refuses

`internal/policy` allows what staff need. The rest is in `Refused` there, each with its reason:

| Acts | Why not |
|---|---|
| `mode-var`, `mode-state`, `mode-pass` | They write into the running mode's script by number, and a wrong one breaks the match |
| `account.create`, `account.password`, `account.set` | Passwords go through the agent's own actions, so that none gets into a log |
| `switch.set`, `switches`, `audit.head`, `acts` | Another act does the same, with more checks |
| `game.*`, `games`, `addon.*`, `addons` | They are about programs on the server's own machine |
| `map.collision`, `map.objects`, `map.routes`, `map.volumes` | Raw geometry for map viewers |
| `integrity.*`, `aimstats.recent` | What players' own computers report, and their statistics from single matches. The privacy notice would have to say so first |
| `anticheat.status`, `banfeed.export` (from OpenWatch v1.0.25) | The same, and fingerprints of banned players' computers, meant for other servers |

## Test

`go vet ./... && go test -race ./...`. The tests use a stand-in for the server's admin surface and for Docker, and kill the agent in the middle of updates.

## Release

Tag `agent-v1.2.3` on `main`. The workflow builds the binary and publishes it in the image `aethyrwatch-agent`, from which a new machine takes it. The run's summary shows the image's digest and the binary's SHA-256: put both into `infra/servers/release.auto.tfvars`. **Running machines keep their agent**: a new one arrives with a new machine (`generation` in `infra/servers/main.tf`). So the panel must go on speaking the protocol of the agents out there.

## Which images it accepts

`image_keys` in its configuration has one or two Ed25519 public keys. Before an update it looks for a signature of exactly this image by one of them, and without one nothing happens: no pull, no block of sign-ins (`internal/host/signature.go`; `agent/PROTOCOL.md`, "Images"). It writes down which images passed (`verified-images` beside its journal, readable by root alone), so a restart or a rollback works without the registry. That an image is on the machine says nothing: the one with the signature gets there unchecked.

The keyless way (Sigstore) is not used. Checking it needs a large library and a trust root that changes, in a program that runs as root. What the key does not stop: somebody who can push to `main`. An image of an older version is refused even with a good signature, except for the way back after a failed rollback; an earlier build of the same version is not.

To change a key: the spare one is already accepted, so sign with that, and put a new spare into `image_keys` for new machines.

## What it does not trust

The server's container may be in other hands, and the folder `config` is its own. So a file there over 256 MB is left out of every copy, with an error in the agent's log, and a rollback leaves such a file as it is; the log and the profiler's answers are read in bounded pieces; and no link leads out of the folder.

## Deleted accounts

The server's `account.delete` erases the password verifier with the ban and the admin right, ends the sessions, unblocks the addresses that the ban blocked, and takes the name out of the others' friends, requests, avoids and recent players. The profile it only renames, to `profiles/<name>.json.removed-<time>`. The agent erases that file (`internal/backup/deleted.go`): right after a deletion in the panel, and every 5 minutes and at each start for those made in the game or on the command line. No copy ever holds such a file. So an account deleted by mistake can only come back from a backup.

While an update or a restart runs, the agent refuses to delete accounts: a rollback would bring them back. **One deleted in the game** in the few minutes between the start of a new version and its rollback does come back; delete it again.

What stays:

| What | How long |
|---|---|
| Encrypted backups from before the deletion, with everything | on the machine: the newest 7, so about a week; in R2: 90 days at most |
| The name in `local/audit.log` and in the panel's audit log: who deleted it, and what staff did to the account before | for good: both logs are chains that no entry can be taken out of. Copies of the panel's database: 14 days more |
| The name in `local/reward_codes.json`, if the account redeemed a code | as long as the code exists |
| The account's number, a checksum of the name, in the profiles of players who ignored or endorsed it | until they change it, or are deleted |
| The name in logs, replays of the other players, match figures and reports | as in the table in `infra/servers/README.md` |
| A second profile with another spelling (`mira` beside `Mira`), which the server makes when an admin types a name that way in the game | until somebody deletes that spelling too: look for it in the account list |

## Restore

On the game server, in Vultr's web console. A backup from the bucket must be decrypted first, on your own PC: the machine does not have the key. `rollback.tar` in `/srv/aethyrwatch/agent` is a plain copy from just before an update, and is there only while one runs, or after its rollback failed.

```sh
systemctl stop aethyrwatch-agent && docker stop openwatch
cd /srv/aethyrwatch && mv config config.old && install -d -m 0700 -o 65532 -g 65532 config
tar -xzf /root/backup.tar.gz -C config --numeric-owner      # rollback.tar: without the z
chown -R 65532:65532 config
systemctl start aethyrwatch-agent                            # it starts the server
```

Look at the player list in the panel. Then delete again what was deleted since the backup, because the backup brings it back: `grep '"act":"account.delete"' config.old/local/audit.log`. Last, delete `config.old` and the decrypted file: they hold everybody's data.

## When a rollback failed

The panel shows `rollback_failed`. The server is off, or runs on a state that nobody checked, and the agent starts nothing by itself. The copy from before the update, `rollback.tar`, stays until a version runs well.

- **In the panel**, go back to the previous version, or update to a fixed one. The agent puts the copy back first. When the server is healthy, it gives the sign-in limit back and deletes the copy.
- **By hand**, when that fails too: read `journalctl -u aethyrwatch-agent` and `docker logs openwatch`, and free the disk if it is full. Restore `rollback.tar` as above, but correct the digest in `/srv/aethyrwatch/agent/image.env` first, because it may name the new version, and start the server with `docker compose --file /etc/aethyrwatch/compose.yaml --env-file /srv/aethyrwatch/agent/image.env up --detach`. The agent then checks it as it checks a new version: it must answer for 45 seconds without a new start. Only after that does it count as repaired, and the agent gives the limit back and deletes the copy. Until then the panel refuses restarts and backups.
