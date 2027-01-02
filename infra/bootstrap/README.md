# Deployment guide

This guide takes you from empty accounts to a running platform: a Kubernetes cluster with the panel, and your first game server.

```mermaid
flowchart LR
    gh["1 · GitHub"] --> keys["2 · Keys"] --> cf["3 · Cloudflare"] --> cloud["4–5 · Cloud:<br>cluster, DNS, buckets"]
    cloud --> img["6–7 · Signing keys,<br>images, data pack"] --> repo["8 · Your settings<br>and secrets"] --> flux["9 · Flux"]
    flux --> auth["10 · Authentik"] --> otf["11 · OTF"] --> srv["12–13 · First<br>game server"]
```

- [What you need](#what-you-need)
- [Keys](#keys)
- [Step by step](#step-by-step)
- [Public page](#public-page)
- [Private forks](#private-forks)
- [Maintenance](#maintenance)
- [Cost](#cost)

## What you need

- Accounts at [GitHub](https://github.com), [Vultr](https://www.vultr.com) and [Cloudflare](https://www.cloudflare.com), and a domain
- `terraform`, `kubectl`, `flux`, `sops`, `age`, `aws`, `openssl` and Python 3 on your computer
- A PC with the game installed, to build the data pack
- A password manager

The files here are made for `aethyrwatch.gg`. In a fork, replace the domain and the GitHub owner first: `git grep -n -e 'aethyrwatch\.gg' -e aethyriion -- ':!server'` finds every place. The [licence](../../LICENSE) asks you to publish the exact source of a server that people outside your household can reach.

Two Terraform roots make the base. You run them yourself, a few times in the life of a deployment. They are separate because Terraform must know a cluster's address before it can plan what goes into it.

| Root | Makes |
|---|---|
| `cloud/` | The Kubernetes cluster, Cloudflare's DNS records, tunnel and firewall rule, and the R2 buckets |
| `cluster/` | Flux, and the key that decrypts `cluster/secrets` |

## Keys

Make them by hand, give each only what the table says, and keep them in a password manager. None belongs in a file here.

| Key | Where it is used | Minimum rights |
|---|---|---|
| Vultr, bootstrap | `VULTR_API_KEY` on your PC, for `cloud/` | Your own user's key. Access control: your PC's address only. Switch the API off again when you are done. |
| Vultr, `otf` | OTF variable `VULTR_API_KEY` | A **service user** `otf` with a policy for `compute.instance.{Create,Delete,List,Read,Update}`, `storage.block.*` and `network.firewall.*`. Access control: the cluster node's address `/32` only (see below). |
| Cloudflare, bootstrap | `CLOUDFLARE_API_TOKEN` on your PC | Account: Cloudflare Tunnel Write, Workers R2 Storage Write. Zone aethyrwatch.gg: DNS Write, Zone WAF Write, Zone Read. Give it an end date. |
| Cloudflare, `otf` | OTF variable `CLOUDFLARE_API_TOKEN` | Zone aethyrwatch.gg: DNS Write, Zone Read |
| R2, state | `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` on your PC | Object Read & Write, bucket `aethyrwatch-tfstate` only |
| R2, backups | `scripts/secrets-init`; only the panel has it | Object Read & Write, bucket `aethyrwatch-backups` only |
| R2, postgres | `scripts/secrets-init`; only the database has it | Object Read & Write, bucket `aethyrwatch-postgres` only. **Not the same key as above**: OTF keeps the cloud keys as plain text in its database. |
| R2, pack, read | OTF variables `pack_access_key`, `pack_secret_key` | Object Read, bucket `aethyrwatch-pack` only |
| R2, pack, write | `AW_PACK_KEY_ID`, `AW_PACK_KEY` on the PC with the game | Object Read & Write, bucket `aethyrwatch-pack` only |
| age, cluster | `TF_VAR_age_key`, `SOPS_AGE_KEY` | `age-keygen -pq`. The public half goes into `.sops.yaml`. A spare one, and what to do if it leaks: `cluster/README.md`, "Secrets" |
| age, backups | nowhere: only to restore a game server | `age-keygen`, another pair. The public half is OTF's variable `backup_recipient`. **Without the private half every off-site backup is worthless**: keep a second copy. |
| Image signing | Secret `IMAGE_SIGNING_KEY` of the GitHub environment `images` | Ed25519, made in step 6. The public half is in `infra/servers/release.auto.tfvars`. |
| Discord webhook | `scripts/secrets-init` | A channel only staff can read |

<details>
<summary><b>What somebody can reach with a stolen key</b></summary>

- *R2, backups:* the game servers' backups, which are encrypted to a key that is not in the cluster. It can read, add, and delete those older than 30 days. The lock holds the rest.
- *R2, postgres:* the database's copies, encrypted with a key that R2 does not keep. It can delete the continuous archive, but not the nightly dumps of the last 12 days.
- *Cloudflare, `otf`:* every DNS name of the zone; Cloudflare has no smaller right. So it can point `panel` or the page elsewhere. *Vultr, `otf`:* every instance of the account, the cluster's node too. Both work only for whoever controls `main` or the cluster, and the Vultr one only from the node's address.
- *Image signing:* nothing alone. Together with the right to write our packages, a version of its own for the game servers.

</details>

**OTF and Vultr's address list.** OTF's requests leave the cluster from its node's public address, so the key `otf` works from there alone: `kubectl get nodes -o wide`, column EXTERNAL-IP. A Kubernetes upgrade or a repair replaces the node, and its address with it. Then plans fail with "Unauthorized IP address" until the new address is in the list; running game servers do not notice.

## Step by step

1. **GitHub first.** Flux applies what is on `main`, and OTF plans it with the cloud keys: who can push to `main` owns everything here.
   - Your account: a passkey or a hardware key as the second factor, and no SMS. No other collaborator, no token and no write deploy key for this repository. Settings, Applications: remove what you do not know.
   - Settings, Actions, General: **require actions to be pinned to a full-length commit SHA**; workflow permissions read-only; Actions may create pull requests, which `upstream.yml` needs for new OpenWatch versions (GitHub has one switch for that and for approving them, and an approval opens nothing here); workflows of all outside contributors wait for approval.
   - Settings, Rules, without anybody who may bypass them: a ruleset for the branch `main` (pull request and status check `ci` needed, no force push, no deletion), and one for all tags (only you may create them, nobody may move or delete them). OTF hears of tags too.
   - Settings, Advanced Security: private vulnerability reporting, secret scanning and push protection.
   - Settings, Environments: make `images`, for the branch `main` alone.
   - Why Flux does not check signed commits: it would check the newest commit alone, OTF follows `main` without such a check and is the worse one to lose, and an unsigned fix in an emergency would stop the cluster's updates.
2. **Keys.** Make both age pairs with `age-keygen -pq`: its new kind, `age1pq1...`, works everywhere here. Put the cluster's public key into `.sops.yaml`.
3. **Cloudflare.** Add the zone aethyrwatch.gg and move the domain's name servers. Switch on R2, and make the bucket `aethyrwatch-tfstate` and its key by hand: the state must have a place before Terraform starts. Copy `cloud/backend.example.hcl` to `cloud/backend.hcl` and `cluster/backend.hcl` with your account ID.
4. **The cloud.** With the keys in the environment and `terraform.tfvars` holding `cloudflare_account_id` and `admin_cidrs` (your address, such as `["203.0.113.7/32"]`):

   ```sh
   cd infra/bootstrap/cloud && terraform init -backend-config=backend.hcl && terraform apply
   ```

5. **The other R2 keys.** The buckets exist now.
6. **The signing keys.** Two pairs, and keep both private halves in the password manager. The second is the spare: it makes it possible to change the first without replacing the machines.

   ```sh
   umask 077; openssl genpkey -algorithm ed25519 -out signing.pem
   openssl pkey -in signing.pem -pubout -outform DER | tail -c 32 | base64     # for image_keys
   ```

   The first private half becomes the secret `IMAGE_SIGNING_KEY` of the environment `images`: paste the file's text. Then delete the files.
7. **Images and the data pack.** `scripts/pack-publish` (see `CLAUDE.md`), push, and tag `agent-v0.1.0`. This makes the packages `aethyrwatch-server`, `aethyrwatch-panel` and `aethyrwatch-agent`. In the settings of each:
   - take away "Inherit access from source repository";
   - Manage Actions access: this repository alone, role Write;
   - Danger Zone: make it **public**, so that the cluster and the game servers can fetch it without a sign-in.

   Nobody ever needs a token with `write:packages`.
8. **The repository.** Put the outputs `r2_host` and `tunnel_id` into `cluster/infrastructure/settings.yaml`, and the panel's digest into `cluster/panel/panel.yaml`, and switch it on in the `kustomization.yaml` beside it. Run `scripts/secrets-init`; it asks for the keys, the output `tunnel_credentials` and a few more. Commit `.sops.yaml`, `cluster/secrets` and the rest, and push to `main`.
9. **Flux.** It reads the repository over HTTPS and needs no key for it.

   ```sh
   umask 077; terraform -chdir=infra/bootstrap/cloud output -raw kubeconfig > ~/.kube/aethyrwatch.yaml
   cd infra/bootstrap/cluster && terraform init -backend-config=backend.hcl && terraform apply -var kubeconfig=$HOME/.kube/aethyrwatch.yaml
   flux get kustomizations --watch
   ```

   **Prove that the database's copies are encrypted,** as soon as `kubectl get backup -n databases` says `completed`. A setting that the backup tool does not know would be dropped without an error, and OTF's cloud keys would lie in R2 in the clear. With the key `R2, postgres` in `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`, and `AWS_DEFAULT_REGION=auto`:

   ```sh
   r2="--endpoint-url https://<r2_host>"
   aws s3 ls $r2 --recursive s3://aethyrwatch-postgres/                       # take a name under pg/base/, one under pg/wals/, later one under dumps/
   aws s3 cp $r2 s3://aethyrwatch-postgres/<name> /dev/null                   # for each: this MUST fail with 400, Bad Request
   ```

   When one can be read, stop: `flux suspend kustomization otf`, and do not give OTF the cloud keys until it is repaired and the readable copies are deleted.
10. **Authentik.** Sign in at <https://auth.aethyrwatch.gg> as `akadmin`; the password is in `cluster/secrets/authentik.authentik-env.sops.yaml`. It asks for a second factor. Once, because no file can set it: System, Settings, **Avatars**: `initials`. The default sends a hash of each person's email address to gravatar.com. Then add yourself and the others as `cluster/README.md` says under "Sign-in", and keep `akadmin` for emergencies.
11. **OTF.** `cluster/otf/README.md`. It needs the Vultr key `otf` with the node's address.
12. **The first server.** Add it in the panel and put its token into OTF's `panel_tokens`. Copy `infra/servers/release.tfvars.example` to `release.auto.tfvars` with the real digests and keys, merge, and approve the plan. With `public = true` in `infra/servers/main.tf` everyone can reach it at once. To try it alone first, set `false` and put your own address into OTF's variable `tester_cidrs` ([Who can reach it](../servers/README.md#who-can-reach-it)).
13. **Set the invite code** in the panel. Until then sign-ups are closed: only an admin can make accounts, in the panel.

Then check the result: `docker pull` of the server's image works without a sign-in, `flux get sources git` is ready, `scripts/otf-workspace check` passes, and the game server answers from another network, such as a phone's.

## Public page

In Cloudflare, under Workers & Pages, connect the repository:

| Setting | Value |
|---|---|
| Build command | `site/check`, which holds back an unfinished page |
| Build output | `site/public` |
| Production branch | `main`, previews off |

It needs no secret. Turn off Web Analytics, and for the zone Rocket Loader and Email Address Obfuscation: they put scripts into the page, which its headers block. [The page's README](../../site/README.md) has the rest.

## Private forks

A fork that only your own household plays on may be private. Then GitHub asks for a sign-in in four places:

| Who | What it needs |
|---|---|
| Flux | `private = true` for `cluster/`, and the private half of a read-only deploy key in `TF_VAR_deploy_key` |
| The cluster | A secret `ghcr` in the namespace `panel` to fetch the panel's image |
| The panel | `REGISTRY_USERNAME` and `REGISTRY_TOKEN`, to look for new server images |
| Game servers | OTF's variables `registry_username` and `registry_token` |

Use classic tokens with `read:packages` of a second GitHub account that can read these packages and nothing else, because a classic token reaches everything its account can read. Rulesets for private repositories need GitHub Pro.

## Maintenance

- **Your address changed:** `admin_cidrs`, then apply `cloud/`. The list is enforced by Vultr.
- **Kubernetes upgrade:** `kubernetes_version`, then apply. Vultr replaces the node: ten minutes or so without panel, and a new address for the key `otf`.
- **Emergency:** `kubectl` with the kubeconfig from an allowed address. For a game server: Vultr's web console, user root, password from OTF's output `root_passwords`.

## Cost

| | $ a month |
|---|---:|
| Game server `vx1-c-8c-16g` | 116.80 |
| Its boot disk (30 GB) and accounts volume (20 GB) | 5 |
| Cluster node `vhp-4c-8gb-amd`; the control plane is free | 48 |
| Two volumes of 10 GB for the cluster | 2 |
| R2: state, pack, backups | 0 to 1 |
| **Together** | **about 172** |

`vx1-c-16c-32g` costs 233.60, which makes it about 289. The domain is extra. The pack is in R2 and not in Vultr's Object Storage, which starts at $18 a month and would add a second kind of key. Traffic beyond what the plan includes is billed by Vultr.
