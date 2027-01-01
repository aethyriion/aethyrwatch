# The cluster

One Vultr Kubernetes node with 4 vCPUs and 8 GB runs everything but the game servers. Flux applies this folder from `main`. If the cluster is down, matches go on and players can still sign in; only the panel, updates, metrics and off-site backups wait.

`flux/` names the parts and their order: `infrastructure` (namespaces, operators) → `secrets` → `databases` → `authentik`, `otf`, `panel`; `monitoring` and `cloudflared` need only the secrets.

## Memory budget

Requests are what the node reserves; limits are where the kernel stops a container. MiB. "Seen" is from a test run of these manifests in kind, without players or game servers. The figure for the panel is from its own tests.

| Part | Request | Limit | Seen |
|---|---:|---:|---:|
| Flux (operator, source, kustomize, helm) | 256 | 896 | 175 |
| cert-manager (3) | 120 | 320 | 70 |
| CloudNativePG and Barman operators | 96 | 296 | 59 |
| PostgreSQL and its backup sidecar | 576 | 1024 | 200 |
| Authentik server | 640 | 1024 | 232 |
| Authentik worker | 448 | 896 | 143 |
| OTF | 256 | 1024 | 80; 424 during a plan |
| VictoriaMetrics | 192 | 448 | 94 |
| Loki | 192 | 512 | 46 with little in it |
| Pyroscope | 160 | 448 | 90 with little in it |
| Alloy, with the check of the game servers from outside | 128 | 256 | 50 without the check |
| vmauth | 24 | 96 | 4 |
| kube-state-metrics | 32 | 96 | |
| udp-probe | 32 | 64 | 22 in a test outside the cluster |
| Grafana | 160 | 384 | 262 |
| cloudflared | 48 | 128 | 21, not connected |
| Panel | 64 | 128 | 28 at its peak |
| The nightly dump, for a few seconds | 64 | 256 | |
| **Total** | **3488** | **8296** | |

The node has 8192, of which Vultr's own parts (kubelet, Calico, CSI, CoreDNS) take an estimated 900. So the limits together are about 1000 more than there is, and not every container can be at its limit at once; what they use in fact is far below. When the dashboard **Cluster** shows over 85% of the node in use, take a larger one (`vhp-4c-12gb-amd`). CPU requests are 0.5 of 4 cores. Something new has to fit in here: update the table with it. The next step up is a larger node, not a second one, because the volumes hang on one.

## Rules

- Images are pinned as `tag@sha256`. Charts are pinned by version, and their images by digest in the values. `scripts/validate` refuses others.
- Nothing listens to the internet: no ingress controller, no load balancer, no NodePort. A new web name needs a DNS entry (`hosts` in `infra/bootstrap/cloud/cloudflare.tf`), a route (`cloudflared/config.yaml`), and two network policies: out of `cloudflared`, into the service.
- Each app's namespace starts with `components/default-deny`: nothing in, nothing out but DNS.
- Pods run as a user without rights, with a read-only file system where the program allows it. The namespaces enforce `restricted`.
- `flux/` must not depend on a value nobody has filled in: `infrastructure/settings.yaml` holds two addresses from Terraform's outputs.

## Secrets

`secrets-templates/` says which keys there are. `scripts/secrets-init` makes the missing files in `secrets/`, encrypted for the key in `.sops.yaml`; `<gen:…>`, `<hex:…>` and `<base64:…>` values it makes itself, and `<input:…>` it asks for. To change one value: `sops cluster/secrets/<file>`, with the private key in `SOPS_AGE_KEY` from the password manager. A value that is in two files (database passwords, OIDC secrets) must change in both. Pods read most secrets at their start only: `kubectl rollout restart` afterwards.

## Sign-in

Everyone who works on AethyrWatch signs in with Authentik and a second factor. The group `admins` gets the panel, OTF and Grafana, and can add and remove people; `moderators` gets the panel, with fewer rights. Players are not here: they have accounts on the game server. `authentik-theme/` has the looks and its own README.

**Add a person**, as anybody in `admins`, in Authentik's admin interface (Directory, Users):

1. Make the user, without a password, and add them to one of the two groups.
2. On the user's page, **Create recovery link**, and send it to them in a way that only they can read. It works once and for a limited time. They choose their second factor and their password with it. **Never set a password for somebody**: whoever knows it first could set up their own second factor.
3. Ask them whether it worked. If the link was "used already", somebody else has the account: deactivate the user at once. Then look at the user's page, *MFA Authenticators*: there is one, and it is theirs.

**A person who forgot the password** gets a new link, which asks for the second factor first. For a **lost second factor**, `akadmin` deletes the old device first.

**Remove a person:** deactivate or delete the user, or take them out of the group. The panel ends their sessions within seconds, or within 5 minutes at most. OTF and Grafana know them until their own session ends.

What `admins` can do is in `authentik/blueprints/25-staff.yaml`: make users, change those that somebody of `admins` made, and fill the two groups. They are not superusers and cannot become any. `akadmin`, the only superuser, is for the rest and for emergencies, and for people that `akadmin` made. **Never make an ordinary user a superuser**: every admin could set a new password for them.

## Database

One PostgreSQL with the databases `authentik`, `otf` and `panel`. Its log goes to R2 all the time and a full copy each night; 14 days are kept. On top comes a plain dump of each database every night. Alerts fire when one of them stops.

OTF keeps its workspace's variables, **the cloud keys**, in its database as plain text. So these copies have a bucket and a key of their own, `aethyrwatch-postgres`, and they are encrypted with a key that R2 does not keep (`ENCRYPTION_KEY` in `secrets/databases.r2-postgres.sops.yaml`). Without it they are worthless; it is as safe as the cluster's age key, which decrypts that file. To change it, change `destinationPath` in `databases/backups.yaml` too, because old and new copies cannot share a folder, and keep the old key for 14 days.

The dumps are locked in R2: for 12 days nobody can delete or change them, not even with the bucket's key. The archive cannot be locked. The tool writes `backup.info` twice for each copy, and PostgreSQL sends a log file again when it did not hear that it arrived; a lock would refuse that, the log would pile up, and the volume would be full within days.

**Restore**, for example after a lost volume. This was rehearsed:

1. `flux suspend kustomization databases`. If the old database still runs, save its last minutes: `kubectl exec -n databases pg-1 -c postgres -- psql -c 'select pg_switch_wal()'`, and wait a minute.
2. In `databases/cluster.yaml` give the archive a new name and add where to restore from. The name in use now is `serverName`, or `pg` if there is none.

   ```yaml
     plugins:
       - name: barman-cloud.cloudnative-pg.io
         isWALArchiver: true
         parameters: { barmanObjectName: r2, serverName: pg-2 } # a new name each time
     bootstrap:
       recovery: { source: old } # with recoveryTarget: { targetTime: "..." } to stop earlier
     externalClusters:
       - name: old
         plugin:
           name: barman-cloud.cloudnative-pg.io
           parameters: { barmanObjectName: r2, serverName: pg }
   ```

3. `kubectl delete cluster.postgresql.cnpg.io -n databases pg`, commit and push, `flux resume kustomization databases`.
4. **Take a full copy at once:** `kubectl create -f cluster/databases/backup-now.yaml`. Until it is done, the new archive cannot be restored.

**From a dump,** when the archive is gone: start an empty database, then per database, with the `aws` command and the bucket's key in the environment:

```sh
sops decrypt --extract '["stringData"]["ENCRYPTION_KEY"]' cluster/secrets/databases.r2-postgres.sops.yaml | base64 -d > /dev/shm/key
aws s3 cp --endpoint-url https://<r2_host> --sse-c AES256 --sse-c-key fileb:///dev/shm/key s3://aethyrwatch-postgres/dumps/<time>/otf.dump .
kubectl exec -i -n databases pg-1 -c postgres -- pg_restore --clean --if-exists --no-owner --role=otf --dbname=otf < otf.dump
rm /dev/shm/key otf.dump
```

## Metrics, logs and profiles

`metrics.aethyrwatch.gg` is Grafana, for `admins` alone.

| What | From | Kept in | For |
|---|---|---|---|
| Figures | the panel, each game server (Alloy there), the cluster | VictoriaMetrics | 90 days |
| Logs | the same, and Kubernetes' events | Loki | 30 days |
| CPU and memory profiles of OpenWatch | Alloy on the game server | Pyroscope | 7 days |
| Players' levels, ranks and visits | the agent, through the panel | PostgreSQL, the schema `stats` | until the account is deleted; visits 90 days |

Game servers send to `ingest.aethyrwatch.gg`. There `vmauth` takes one token per server, which can only write, and puts the server's name on its metrics. For one more server, add `TOKEN_<SERVER>` to the secret `ingest`, a user to `monitoring/vmauth-config.yaml`, and the token to OTF's variable `telemetry_tokens`.

**From outside**, Alloy in the cluster does every 30 s what a player's launcher does first: it asks each game server's sign-in port for its version, and looks whether the lobby and the voice chat take a connection (`monitoring/config.alloy`, `probe_success`). The agent's own status comes from the machine itself, so only this notices a firewall, a DNS name or a network that keeps players out. The game's UDP port gets the route probe that a joining launcher sends, from the pod `udp-probe` (`monitoring/udp-probe.py`), because Alloy's prober knows no UDP. Nobody is signed in, and the voice chat's UDP ports are not asked. For one more server, add its three targets there and its address to `TARGETS` in `monitoring/udp-probe.yaml`. While `public` in `infra/servers/main.tf` is `false`, the check fails unless the node's address is in `tester_cidrs`.

**Who wrote or whispered to whom never leaves a game server**: its Alloy drops those lines. The privacy notice promises that, and the periods above too. Change them together.

## Alerts

Grafana sends them to one Discord channel. Rules and dashboards are files in `monitoring/`; what somebody changes in Grafana's site is gone when its pod is.

## Updates

Change the version and the digest in the same commit, one program at a time.

- **PostgreSQL and Authentik: read the release notes first,** and take a full copy of the database (`kubectl create -f cluster/databases/backup-now.yaml`). A new major version of PostgreSQL changes its files for good. Authentik changes its database at the first start and cannot go back: the way back is a restore. Go through its versions in order, without leaving out one that its notes ask for, and run `panel/test-authentik.sh` before the merge.
- **The database's backup plugin:** look whether the new chart still knows `sseCustomerKey` (`helm show crds`), and repeat the check in `infra/bootstrap/README.md`, "Prove that the database's copies are encrypted". Kubernetes drops a setting that it does not know without an error.
- Flux itself is pinned in `infra/bootstrap/cluster`.
