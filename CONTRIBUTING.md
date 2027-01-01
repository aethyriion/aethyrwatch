# Contributing

Thank you. This is a small project, so please open an issue before a large change.

- **`server/` is not ours to change.** It is OpenWatch, byte for byte, and CI fails otherwise. Improvements to the game server belong to the OpenWatch project.
- **Never add game files** or anything you extracted from one, and no keys, real names or addresses. `git config core.hooksPath scripts/hooks` switches on a check for that.
- `CLAUDE.md` has the rules and how to test each part, and `scripts/validate` checks the infrastructure. Commit messages follow [Conventional Commits](https://www.conventionalcommits.org).
- A pull request from outside waits for a maintainer before CI runs. It never gets secrets, and nothing is deployed from it.

## Licence

What you contribute comes under the licence of this repository, `LicenseRef-OpenWatch-Snapshot-1.0` (`LICENSE`), and you confirm that you have the right to give it. Name the source and the licence of anything that is not your own.

Holes in the security: `SECURITY.md`.
