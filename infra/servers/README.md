# Game servers

One entry in `servers` in `main.tf` is one region: a machine, a volume for the accounts, a firewall and a DNS name. OTF plans it when it is merged, and a person approves the plan.

- [Who can reach it](#who-can-reach-it)
- [Add a server](#add-a-server)
- [Change the size](#change-the-size)
- [Remove a server for good](#remove-a-server-for-good)
- [A test server for a few hours](#a-test-server-for-a-few-hours)
- [Restore the accounts](#restore-the-accounts)
- [What the server keeps](#what-the-server-keeps)

```mermaid
sequenceDiagram
    actor You
    participant OTF
    participant Vultr
    participant VM as New machine
    participant Panel
    You->>OTF: merge, approve the plan
    OTF->>Vultr: machine, volume, firewall, DNS
    VM->>VM: cloud-init: Docker, volume, agent
    VM->>VM: agent: data pack, signature, start the server
    VM->>Panel: connect
```

A new machine sets itself up: cloud-init installs Docker, mounts the volume and takes the agent out of its image; the agent downloads the data pack, checks the signature of the server's image, starts it and connects to the panel. Nobody signs in to it. There is no SSH, and only the game's ports are open: TCP 13724, 13726, 13728, 5222, 13729 and UDP 13730, 3850-4149.

## Who can reach it

Everyone: `local.public` in `main.tf` is `true`. The licence counts a server as public once anybody from outside the owner's household can reach it, and then its exact source must be public too.

With `false`, the game's ports are open only to the addresses in OTF's variable `tester_cidrs`, and to nobody when that is empty. That is the way to try a server alone first. The switch changes firewall rules only; no machine is touched.

## Add a server

Add the entry, add its token to OTF's variable `panel_tokens`, merge, approve. For its metrics and the check from outside: `cluster/README.md`, "Metrics, logs and profiles".

## Change the size

Change `plan`, and with it `matches_per_core` and `max_ram`; the figures are beside them. **This makes a new machine.** Vultr can grow some instances in place, but not to a smaller plan, and a VX1 server's boot disk makes that a separate path nobody has tried here; a new machine is the same every time. What happens: the old machine is deleted, the volume moves to the new one, which starts with the same accounts and the same version. Players are cut off and wait a few minutes, and the address follows in DNS within one. So first set the login limit in the panel and let the matches end.

The new size appears in the plan as `must be replaced` on `vultr_instance`, `vultr_block_storage.boot` and nothing else. **If the plan replaces or deletes `vultr_block_storage.state`, do not approve it.** Terraform refuses it too.

## Everything else changes nothing by itself

Changes to cloud-init, the agent's version or `release` do **not** touch a running machine, and the plan does not show them. They count for the next new machine. To make one on purpose, raise `generation` in the entry. A new OpenWatch version comes from the panel's Update button.

## Boot disks

VX1 machines boot from a Block Storage volume. When the machine is deleted, Vultr leaves that volume behind and bills it. So here the boot disk is a resource of its own, `vultr_block_storage.boot`: Terraform makes it, attaches it, and deletes it after its machine. If deleting fails, it stays in the state, and the next apply tries again.

After each replacement or removal: `scripts/vultr-orphans`. It lists volumes that hang on nothing, tells boot disks from accounts, and deletes nothing.

## Remove a server for good

1. In the panel, take a backup and try to decrypt it.
2. `terraform state rm 'module.server["berlin"].vultr_block_storage.state'` against OTF's workspace, so the volume stays when the rest goes.
3. Remove the entry, merge, approve. If the boot disk could not be deleted because its machine was still going, run the plan again.
4. Delete the volume in Vultr's console when you are sure.

## A test server for a few hours

`scripts/test-server up` makes a small machine at `test.aethyrwatch.gg` with the version of the open import, before it is merged, and prints a sign-up code. `--players 2` starts a match with two players, `--ref main` takes another branch whose image `test-image.yml` built. `status` shows it again, `down` ends it. It costs $0.08 an hour.

**Once, before the first one, it needs a token for the panel:**

1. In the panel, under Servers, "Add a server": the name in OTF is `test`, and tick that it is a test server.
2. Put the token into OTF's variable `panel_tokens`, beside the others: `{ chicago = "…", test = "…" }`. Every later test server uses it again.

- **The panel manages it** like a real one: players, matches, accounts, settings, the sign-up code. It is in the list a few minutes after `up`, and leaves it ten minutes after its end. The tick keeps it out of the alerts, the metrics and the players' history, and the panel offers it no update.
- **It ends by itself**, after 6 hours or `--hours`: the job `test-server-end` in the cluster looks every 15 minutes, and an alert comes when it is still there 45 minutes later.
- **Its accounts go with it.** Its agent makes backups as on a real server, encrypted and under `servers/test/` in the bucket, which deletes them within 90 days.
- **The image is not signed**, so no real server installs it. Here the machine fetches it before the agent starts, and the agent takes the one it finds. The token is good for the server `test` alone.
- **Everybody can reach it**, as a real one, and needs the sign-up code for an account. The image names the public commit it was built from, as the licence asks.
- The script sets OTF's variable `test_server` and approves the plan itself, but only one that changes nothing beside `module.test`. Anything else that waits in `infra/servers` must be approved or discarded first.

`OTF_TOKEN` is OTF's site token: `cluster/otf/README.md`, "Setting it up".

## Restore the accounts

A new machine with an empty volume starts with no accounts. To put a backup back: download `servers/<name>/<file>.tar.gz.age` from the bucket, decrypt it on your PC (`age -d -i <backup key>`), and follow "Restore" in `agent/README.md` on Vultr's web console.

## What the server keeps

Read from the source of OpenWatch v1.0.8 and our switches (`compose.yaml`). The privacy text on the public page must say the same.

| What | Where on the volume | How long |
|---|---|---|
| Accounts, password verifiers, profiles, bans, settings, blocked addresses, audit log (also kicks by the integrity check) | `config/local`, `config/profiles` | until deleted |
| Addresses of the last 7 days and live sessions | `config/local/signon_sessions.json` | 7 days |
| Replays | `config/local/replays` | each player's last 10 matches; pinned ones up to 365 days; 1 GB in all |
| **Aim figures, per player and match**: one line with the name in the server log | `config/logs` | as the server log |
| **Aim figures, summed per player**: matches, flicks, snaps, reactions, presses, clicks, turns, last match, and whether admins were told | `config/logs/moderation/aim.json` | 60 days after the player was last seen |
| Kill cams of players who left right after one | `config/logs/*-killcam-leave-*.prp` | 14 days, 1 GB in all: **the agent deletes them**, the server never would |
| Every move and shot of a match, and aim figures in a file per match | `config/logs/*-inputs.jsonl*`, `*-aimstats.json` | **off** (`record_inputs`), and then as above |
| **Player reports**: time, the reporter's account, the reported player's number, the category, and two texts from the game client of up to 511 bytes each, `reason` and `context` | `config/logs/moderation/player-reports-*` | 30 days, 16 MB |
| Client reports: crashes, ping results, screen times, commands and voice lines used | `config/logs/telemetry.jsonl` | 128 MB, no age limit |
| Integrity reports; names of unknown programs are replaced by codes whose key changes each month and is never stored | `config/logs/integrity` | 30 days, 64 MB |
| Server log | `config/logs`, and the system's journal (300 MB, 7 days) | 50 MB. Public addresses are replaced by tags that change at each start. |
| **Chat, in the server log**: time, channel, the sender's name, the number of characters; for a whisper also the recipient's name; who squelched whom; chat commands | `config/logs`, journal | as the server log. **It never leaves the machine**: `alloy.alloy` drops these lines, the agent takes them out of the log in the panel (since 0.4.0), and the rest of the log goes to Loki for 30 days |
| The text of chat and whispers | nowhere, except what a player report may hold, below | |
| Voice | nowhere: only passed on | |

- **Nobody is banned by the aim figures.** Admins see a name when several signs come together, and decide.
- **`reason` and `context` of a player report are stored as the game client sends them.** The source does not say what the client puts into `context`. Until somebody has looked at a real report, treat it as text that may quote chat, and say so in the privacy text.
- **The integrity check** (`--integrity=enforce`, the server's default) is on, and a player gives consent in the launcher first. It covers the game's modules, comparing its files, checks of its memory, and the hashes of the launcher and its DLL. A finding kicks; a ban is a person's decision. **Off by default, and off here:** looking at handles that other programs hold, looking at windows, and the check for a clean install (`local/clean_policy.json` is left out on purpose).
- The public page must say who runs the server, what is checked, how long it is kept, and whom to ask.

The sums stay below 5 GB of the 20. Backups hold the first row only, encrypted before they leave the machine, and R2 deletes them within 90 days. The copy for a rollback, which also has the sessions, exists only while an update runs, or after a failed rollback until a version runs again.

What stays of a deleted account, and for how long: `agent/README.md`, "Deleted accounts".
