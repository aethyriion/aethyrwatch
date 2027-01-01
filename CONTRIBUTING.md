# Contributing to AethyrWatch

Thank you for helping! Small fixes can go straight into a pull request. For anything larger, please open an issue first, so that nobody works for nothing.

## Set up

```sh
git clone https://github.com/aethyriion/aethyrwatch.git
cd aethyrwatch
git config core.hooksPath scripts/hooks
```

The last line switches on a check before each commit. It refuses game files, secrets, and an author address that is not your GitHub noreply address. GitHub shows yours under [Settings, Emails](https://github.com/settings/emails).

## Test your change

| Part | You need | Run |
|---|---|---|
| `agent/` | Go | `cd agent && go vet ./... && go test -race ./...` |
| `panel/` | Go, Docker | `panel/test.sh` |
| `panel/ui/` | Node.js | `npm ci && npm run check && npm run lint && npm test` |
| `infra/`, `cluster/`, `scripts/` | terraform, kubectl, kubeconform, shellcheck, actionlint, zizmor | `scripts/validate` |
| `site/` | Python | `site/check --preview` |
| `authentik-theme/` | Docker, Chromium, Playwright | `authentik-theme/tests/test_theme.py <folder>` |

`panel/dev.sh` starts the panel with simulated servers at <http://127.0.0.1:8080>, which is the easiest way to see a change.

## Rules

- **Do not change `server/`.** It is OpenWatch, byte for byte, and CI fails otherwise. Improvements to the game server belong to the OpenWatch project.
- **Never add game files** or anything extracted from one, and no keys, real names or private addresses.
- **Only add to the [agent protocol](agent/PROTOCOL.md).** Agents that are already running must keep working with a newer panel.
- **Pin what you add:** images by digest, actions by commit, charts and providers by version.
- **Add a test** that fails without your change, if it fixes a bug.

[`CLAUDE.md`](CLAUDE.md) has the same rules in more detail, with recipes for common tasks. It is written for AI coding assistants, but works for people too.

## Pull requests

1. Create a branch from `main`.
2. Use [Conventional Commits](https://www.conventionalcommits.org), such as `fix(panel): keep the filter after a reload`.
3. Say what changed, why, and how you tested it.

A maintainer approves each CI run of an outside contributor. Pull requests never get secrets, and nothing is deployed from them.

## Licence

By contributing, you agree that your work is available under [the licence of this repository](LICENSE), and you confirm that you have the right to give it. Name the source and the licence of anything that is not your own.

Please follow our [Code of Conduct](CODE_OF_CONDUCT.md), and report security problems [privately](SECURITY.md).
