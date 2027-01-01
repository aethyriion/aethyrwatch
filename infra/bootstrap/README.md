# From nothing to a running platform

Terraform for what must exist before Flux and OTF can work. A person runs it from their own PC, a few times in the project's life. There are two roots, because Terraform must know a cluster's address before it can plan what goes into it: in one root, the first apply works and the first replacement of the cluster cannot be planned.

- `cloud/`: the Kubernetes cluster, Cloudflare's DNS records, tunnel and firewall rule, and the R2 buckets
- `cluster/`: Flux and the key that decrypts `cluster/secrets`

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
| Image signing | GitHub Actions secret `IMAGE_SIGNING_KEY` | Ed25519, made in step 6. The public half is in `infra/servers/release.auto.tfvars`. |
| Deploy key, Flux | `TF_VAR_deploy_key`, for `cluster/` | This repository, **without** "Allow write access". Only while it is private. |
| GHCR, 3 tokens | `scripts/secrets-init` (cluster, panel), OTF variable `registry_token` (game servers) | Classic tokens of the reader account with `read:packages` and nothing else. Only while the packages are private. |
| Discord webhook | `scripts/secrets-init` | A channel only staff can read |

**What a stolen one reaches.**

- *R2, backups:* the game servers' backups, which are encrypted to a key that is not in the cluster. It can read, add, and delete those older than 30 days. The lock holds the rest.
- *R2, postgres:* the database's copies, encrypted with a key that R2 does not keep. It can delete the continuous archive, but not the nightly dumps of the last 12 days.
- *Cloudflare, `otf`:* every DNS name of the zone; Cloudflare has no smaller right. So it can point `panel` or the page elsewhere. *Vultr, `otf`:* every instance of the account, the cluster's node too. Both work only for whoever controls `main` or the cluster, and the Vultr one only from the node's address.
- *Reader tokens:* our three images, to read. Each one could read all three: GitHub cannot narrow a token to one package, so the account is what is narrow. *Deploy key:* the source, to read.
- *Image signing:* nothing alone. Together with the right to write our packages, a version of its own for the game servers.

GitHub's container registry takes classic tokens only, no fine-grained ones. That is why there is a reader account: a classic token reaches all that its account can read, and this account can read nothing else.

**OTF and Vultr's address list.** OTF's requests leave the cluster from its node's public address, so the key `otf` works from there alone: `kubectl get nodes -o wide`, column EXTERNAL-IP. A Kubernetes upgrade or a repair replaces the node, and its address with it. Then plans fail with "Unauthorized IP address" until the new address is in the list; running game servers do not notice.

## Order

1. **GitHub first.** Flux applies what is on `main`, and OTF plans it with the cloud keys: who can push to `main` owns everything here.
   - Your account: a passkey or a hardware key as the second factor, and no SMS. No other collaborator, no token and no write deploy key for this repository. Settings, Applications: remove what you do not know.
   - Repository, Settings, Actions, General: **Require actions to be pinned to a full-length commit SHA**; workflow permissions read-only; Actions may not approve pull requests.
   - **While the repository is private, GitHub's free plan has no branch protection and no rulesets.** Until the launch, the lines above are all that protects `main`, and OTF's plans that a person approves. GitHub Pro, $4 a month, has rulesets for private repositories too: then do step 2 of "Going public" now.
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

   The first private half goes into the repository's Actions secret `IMAGE_SIGNING_KEY` (Settings, Secrets and variables, Actions: paste the file's text). Then delete the files.
7. **Images and the data pack.** `scripts/pack-publish` (see `CLAUDE.md`), push, and tag `agent-v0.1.0`. This makes the packages `aethyrwatch-server`, `aethyrwatch-panel` and `aethyrwatch-agent`. **They stay private as long as the repository is**: the licence wants the source of what we give out to be public. For each, in its settings:
   - take away "Inherit access from source repository";
   - Manage Actions access: this repository alone, role Write;
   - Manage access: nobody but you, and the **reader account** with Read. That is a second GitHub account, a machine account, which GitHub allows one person once. Give it a second factor too. Never put it into the repository.

   As the reader account, make three classic tokens with `read:packages` and an end date after the launch: for the cluster, the panel and the game servers. Nobody ever makes a token with `write:packages`.
8. **The repository.** Put the outputs `r2_host` and `tunnel_id` into `cluster/infrastructure/settings.yaml`, and the panel's digest into `cluster/panel/panel.yaml`, and switch it on in the `kustomization.yaml` beside it. Run `scripts/secrets-init`; it asks for the keys, the output `tunnel_credentials` and a few more. Commit `.sops.yaml`, `cluster/secrets` and the rest, and push to `main`.
9. **Flux.** `ssh-keygen -t ed25519 -N '' -C flux -f flux`. In GitHub: Settings, Deploy keys, add `flux.pub`, no write access.

   ```sh
   umask 077; terraform -chdir=infra/bootstrap/cloud output -raw kubeconfig > ~/.kube/aethyrwatch.yaml
   export TF_VAR_deploy_key="$(cat flux)"; rm flux flux.pub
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
12. **The first server.** Add it in the panel and put its token into OTF's `panel_tokens`. Copy `infra/servers/release.tfvars.example` to `release.auto.tfvars` with the real digests and keys, merge, and approve the plan. **With `public = true` in `infra/servers/main.tf` everyone can reach it at once.** The licence calls a server public as soon as somebody from outside your household can reach it, and its source must be public then. To try it alone first, set `false` and put your own address, and those of people in your household, into OTF's variable `tester_cidrs`.
13. **Set the invite code** in the panel. Until then sign-ups are closed: only an admin can make accounts, in the panel.

## Going public

In this order, and steps 1 to 4 in one sitting: `main` has no protection until step 2, and Flux and OTF do what it says. **The game servers were opened before this**, and the licence wants the source public as soon as strangers can reach them. So do not wait with step 1. If it has to wait, set `public = false` in `infra/servers/main.tf` until then. Before step 3 no page may point to the source.

1. **Look once more** at what becomes visible: `scripts/validate`; `git log --all --format='%an %ae %ce'` for names and addresses that should not be there; and a secret scanner over the whole history, such as `gitleaks git --redact=100`. Its many hits in `server/data` and in tests are hashes and made-up values. GitHub keeps commits that were replaced, and those of closed pull requests: only its support can remove them. Then Settings, General: make the repository **public**.
2. **Rulesets** (Settings, Rules), both without anybody who may bypass them:
   - branch `main`: pull request needed, status check `ci` needed, no force push, no deletion;
   - tags `agent-v*`, and a second one for all tags (`**`): only you may create them, nobody may move or delete them. OTF hears of tags too.

   Actions, General: workflows of all outside contributors wait for approval. Advanced Security: switch on **private vulnerability reporting**, secret scanning and push protection.
3. **Packages:** make all three public.
4. **The signing secret:** make the environment `images`, for the branch `main` alone, put `IMAGE_SIGNING_KEY` there and delete the repository's secret of that name. In `.github/workflows/images.yml`, jobs `key` and `sign`, add `environment: images`. The key and the agents' check stay the same.
5. **The public page.** In Cloudflare: Workers & Pages, connect this repository. Build command `site/check` (it holds back an unfinished page), build output `site/public`, production branch `main`, previews off, domain `aethyrwatch.gg`. It needs no secret. Turn off Web Analytics, and for the zone Rocket Loader and Email Address Obfuscation: they put scripts into the page, which its headers block.
6. **The servers** are open already (`public = true` in `infra/servers/main.tf`). Empty OTF's variable `tester_cidrs`: it does nothing now.
7. **Take the private keys back.**
   - Delete `cluster/secrets/panel.ghcr.sops.yaml` and `panel.registry.sops.yaml`, with their templates, then restart the panel.
   - Empty OTF's `registry_username` and `registry_token`.
   - Apply `cluster/` with `-var private=false`, and make `false` the default there. Delete the deploy key in GitHub.
   - Last, delete the three tokens and the reader account. Game servers that still have the token try without one when GitHub refuses it.
8. Check: `docker pull` of the server's image without a sign-in; the panel finds versions; `flux get sources git`; `scripts/otf-workspace check`; a game server's address from a phone's network.

## Later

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
