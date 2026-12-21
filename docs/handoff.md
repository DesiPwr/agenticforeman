# Handoff: where the project stands

Written 2026-11-26 at the end of the design session, for the next session started in this repo.

## Decisions already made

- Name AgenticForeman, command `afm`. Go, Apache-2.0, stdlib-leaning, high test coverage.
- Agents are headless `claude -p` processes on the operator's own Claude Code login, behind a runtime
  adapter so other AI runtimes can plug in later. Never read, copy or forward credentials.
- Merging: CI may approve; the person who started the run (or a configured GitHub team) gets the PR
  approved and merges with one command. afm never merges on its own.
- Organisation-specific rules (Jira statuses, team rules, review standards) live in a private pack,
  never in this repo.
- Full design: `docs/design.md` (exported from the design doc, which also has diagrams and a
  walkthrough tab).

## Plan: build a kernel by hand, then let afm build itself

The kernel was tracked in Linear. Label `kernel` = build by hand, `afm-built` = afm builds it once
the kernel runs.

| Order | Kernel piece |
| --- | --- |
| 1 | Scaffold: Go module, layout, lint, CI with race tests and coverage |
| 2 | Store for runs, tickets and sessions (SQLite) |
| 2 | Linear adapter: ready tickets via "blocked by", status moves, comments |
| 2 | Claude CLI runner: start, resume, stream-json, time cap, auth and usage failures |
| 2 | Worktree sandbox per ticket (this repo needs no Docker) |
| 2 | Review gate: tests, lint, coverage, reviewer agent, fix rounds |
| 2 | GitHub PRs: push (never force), open PR, Done on merge |
| 3 | Scheduler with `afm run` and `afm status` |
| 4 | Self-hosting release: afm runs from a tagged binary, never from a branch it is changing |
| Before coordination features | Spike: hooks deliver messages mid-turn |

The scaffold came first; the pieces marked 2 in any order; then the scheduler, then the release.
Work test-first: a test is seen to fail before the code that makes it pass.

## Environment facts

- Commits use the identity set in the repo's git config.
- `~/.afm-env` (mode 600) holds `LINEAR_API_KEY`. Load it in a subshell; never print it.
- Go 1.25 or later.
