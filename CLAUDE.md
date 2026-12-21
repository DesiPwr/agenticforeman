# CLAUDE.md

Conventions for AgenticForeman. Start with `docs/handoff.md`, then `docs/design.md`.

When the operator asks you to watch afm for them, answer its decisions or merge what it has ready,
follow `docs/operator-session.md`, not the rest of this file: it is for building afm, that is for
running it.

## Principles

- Verify before you assert: read the file or run the command, say what you checked, label anything unchecked.
- A test proves nothing until it has been seen to fail; say "not run" rather than imply a pass.
- Check the result itself, not just the exit code.
- State confidence honestly and correct mistakes plainly.
- Anything organisation-specific (trackers, repos, rules of one team) belongs in a pack, never in this repo.

## Code

- Go, stdlib-leaning. A new dependency needs a reason written in the PR.
- Small files and functions, early returns, comments that explain why rather than what.
- Accept interfaces, return structs; keep interfaces small and define them where they are used.
- Wrap errors with `fmt.Errorf("context: %w", err)`; a lookup miss returns an error, never `(nil, nil)`.
- `context.Context` is the first parameter and is never stored in a struct. No globals, no `init()`.
- Logging with `log/slog`; storage with `database/sql` and SQLite.

## Tests

- Test-first. Table-driven tests next to the code; integration tests behind `//go:build integration`.
- CI runs `go test -race -covermode=atomic` and fails under 80% coverage.
- Test against real SQLite and real git worktrees; fake only external services (Claude CLI, Linear, GitHub).

## Product rules

- Agents run through a runtime adapter. The Claude Code CLI (operator's own login) is the first and default
  adapter; others plug in behind the same interface. Never read, copy or forward credentials.
- Rules that must hold are enforced in conductor code or hooks, not in prompt text.
- afm never merges on its own; a person merges.
- afm runs from a tagged release, never from a branch it is changing.

## Git

- Conventional commits: `type(scope): summary` (feat, fix, docs, refactor, test, ci, chore, perf, build).
- No rebase or force push on shared branches.
- No em dashes in code, docs, commit messages or PR bodies.
- No AI attribution trailers in commits or PRs.
