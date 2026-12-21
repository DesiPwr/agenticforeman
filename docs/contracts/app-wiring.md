# Contract: app wiring for packs

Package `internal/app` turns a loaded `pack.Pack` into the tracker a run builds from and the
checks `afm pack check` and `afm serve --pack` run. This contract covers that wiring only.

## Entry points

- `PackCheck(ctx, dir string, w io.Writer) error`: `afm pack check`. Loads the pack in `dir`
  with `pack.Load`, prints its setup steps to `w`, runs the checks below and prints that it
  passed. Any failure is returned, so the command exits non-zero.
- `Serve(ctx, cli.ServeOptions) error` with `Pack` set: loads and checks the pack the same way
  before it opens its store, and refuses to start with `pack <dir> fails its checks: <each
  failure>`, or with the `pack.Load` error unwrapped.

## What refuses a pack

Both entry points refuse, naming the cause, when:

| Cause | Comes from |
| --- | --- |
| `pack.toml` is missing or malformed, or names an unknown key or section | `pack.Load` |
| `[tracker]` is incomplete for its kind | `pack.Load` |
| a `file` tracker's `team` is not its `prefix` | `pack.Load`: `[tracker] team "X" must equal prefix "Y"` |
| a `github` tracker has no `repo`, a repo not `owner/name`, a prefix not capitals and digits, or a `team` other than its prefix | `pack.Load` |
| the rules in `rules/` are over `pack.MaxRuleBytes` (64 KiB) together | `pack.Load`: names the size in bytes and the limit |
| a rule link or plugin link is broken | `pack.Load` |
| a `linear` pack has no `LINEAR_API_KEY` | `ErrNoLinearKey` |
| the tracker cannot be opened (a `file` pack's directory is missing, a relative program) | the tracker adapter's `New` |
| the tracker does not answer a `ListReady` of the team's ready tickets | the check, one error |
| a ready, building, in review or done status is not one the tracker lists | the check, one error each |

Rules are what `pack.Load` read: files in `rules/` in name order, hidden files (names starting
with `.`) and files empty after trimming skipped.

## The tracker a pack opens

| Kind | Tracker |
| --- | --- |
| `linear` | `linear.Client` with `LINEAR_API_KEY`; no other kind needs that key |
| `file` | `filetracker.New(dir, Config{Prefix, Statuses, Done, AnyStatus: true})`. `Statuses` are the pack's ready, building, review and done names, in that order, each once; `Done` is the pack's done name. `AnyStatus` lets ticket files sit in statuses the pack does not name (Backlog, say): they are read and count as not done blockers, but afm only creates tickets in and moves them to the pack's statuses |
| `command` | `commandtracker.New(Config{Program, Args})` |
| `github` | `githubtracker.New` over the operator's gh for `repo`, with the pack's ready, building, review and QA failed names as open statuses (labels), done closing as completed and `closed` as not planned. With no pack, a run's or plan's tracker is its `--github-repo`'s (`Pack.ForRepo`), and a server's is a `githubtracker.Router` finding each key's repository among its kept projects. No repository at all is `ErrNoGitHubRepo` |
