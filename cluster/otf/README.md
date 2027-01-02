# OTF

OTF plans and applies `infra/servers` at <https://otf.aethyrwatch.gg>. It holds the Terraform state, which contains the panel tokens and root passwords, and the Vultr and Cloudflare keys that can create and delete game servers, **as plain text in its database**. That is why the database's copies are encrypted and have a key of their own (`cluster/README.md`, "Database").

## Why no pull request can start a run

Anybody can open a pull request in a public repository. A plan of one would run a stranger's Terraform, with any provider it names, in the pod that holds the keys. OTF has no single switch for this, so four things stand in the way. The first is enough alone; the others hold if somebody breaks it.

1. **Cloudflare drops the event before OTF sees it.** GitHub names each webhook's event in the header `X-GitHub-Event`. The rule `otf_push_only` in `infra/bootstrap/cloud/cloudflare.tf` blocks every request to OTF whose header is anything but `push`. OTF learns of pull requests in no other way: it does not poll. A push to a fork calls the fork's webhooks, not ours.
2. **The workspace makes no speculative plans** (`speculative-enabled: false`) and follows the branch `main`, only when `infra/servers/**` changes. `scripts/otf-workspace set` sets this.
3. **The GitHub App does not subscribe to pull requests.** OTF asks for the event when it makes the App. Take it away afterwards: GitHub, the App's settings, *Permissions & events*, untick *Pull request*.
4. **`main` is protected** in GitHub: changes come through a pull request that a maintainer merges. `infra/bootstrap/README.md`, step 1, has the settings.

`scripts/otf-workspace check` proves 1 and 2: it reads the settings back, and knocks on the webhook from outside with a pull request's header, which must give 403. Run it after each change to OTF or to Cloudflare's rules. It also fails when there is a second workspace, which it would not check.

**Two things this does not cover.** Both need somebody who can already write to the repository:

- **A pushed tag reaches OTF too.** It is a `push` event, and this version of OTF lets tags through when the workspace has no tag pattern. The ruleset for tags closes this (`infra/bootstrap/README.md`, step 1).
- **A plan already runs code.** Auto-apply is off, so a person reads each plan before it *changes* anything (but for the test server: `scripts/test-server` and the job `test-server-end` approve a plan that touches nothing else). But making the plan runs the providers and data sources that `main` names, in the pod with the cloud keys, before anybody has read it. Whoever gets a commit onto `main` can take the keys. So the review happens in the pull request, not in the plan.

## Setting it up

After Authentik works (`infra/bootstrap/README.md`):

1. Sign in with a user whose name is in `OTF_SITE_ADMINS`.
2. Open `/app/github-apps`: make the App, install it on this repository only, and untick its pull request event (3 above).
3. `OTF_TOKEN=... scripts/otf-workspace set`. It makes the organization and the workspace, and asks for the variables.
4. In the organization, *VCS providers*: make one from the App's installation. Then `scripts/otf-workspace set --vcs-provider <its ID>`.
5. `scripts/otf-workspace check`.

`OTF_TOKEN` is `OTF_SITE_TOKEN` of `cluster/secrets/otf.otf-env.sops.yaml`. Give it to the script through a password manager, not on the command line.

`/metrics` and `/debug` have no sign-in in OTF. The tunnel answers 404 for them (`cluster/cloudflared/config.yaml`), and VictoriaMetrics reads the metrics inside the cluster.
