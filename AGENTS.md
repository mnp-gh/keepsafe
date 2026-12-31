# Agents

These are the rules here that need judgment. Everything that can be checked is checked by `scripts/check`, so these stay short. When you're corrected, don't add a line here: see the last rule.

## Checks

- `scripts/check fast` covers changed files, and `scripts/check all` covers everything. CI, `.githooks/pre-commit` and the Claude Stop hook all run it. Enable the git hook once per clone or worktree with `git config core.hooksPath .githooks`.
- When a check fails, fix the root cause. Never silence it: no `//nolint`, no `eslint-disable`, and no new baseline entries unless the user agrees.
- Gate chained commands with `&&`, never `;`, and confirm every step's `-ok` marker printed.

## Decisions

- Ask the user before every design decision, however small: names, status codes, config shapes, ADRs, thresholds. Offer options with their trade-offs and never pick silently. If a new choice comes up mid-change, stop and ask.
- Make the smallest change that fully solves the task.

## Work

- One GitHub issue per piece of work, under its milestone, with one branch and one PR each. The user says when to merge, and merges are rebase-merges.
- Several agents share the main checkout, so never switch branches there. Work in a worktree: `git worktree add ../<repo>-<topic> -b <branch> origin/main`. Before pushing, check that `git log origin/main..` holds only your commits.
- Stacked PRs: retarget the stacked PR to `main` before its base branch is deleted, or GitHub closes it.

## Code

- Ports and adapters: an adapter lives under its port (`internal/storage/telegram`, `internal/auth/cloudflare`), and no third-party service is named outside its adapter and `cmd/*/main.go`.
- No comments except doc comments on exported identifiers. Put rationale in an ADR (`docs/adr`), the issue, or the commit message.
- Use the vocabulary in `GLOSSARY.md`.
- Build frontend UI only with the `impeccable` skill.

## Corrections become checks

When the user corrects you, open an issue in the **P0 · Code quality** milestone proposing a deterministic check: a lint rule, arch test, type or API change that makes the mistake impossible. The user decides. See #398.
