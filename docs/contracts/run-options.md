# Contract: run.options, a run's base branch

Files: `internal/cli/commands.go`, `internal/cli/api.go`, `internal/app/serve.go`,
`internal/app/lanes.go`, with the additive fields below in `internal/api` and `internal/plan`
and one new function in `internal/sandbox`.

A base branch left out means "the repository's own default branch", never `main`.

## Flags

- `afm run`, `afm start`, `afm project add`: `--base` defaults to empty (was `main`).
  Empty means the repo's default branch. A project kept with no base keeps none.
- `afm plan`: new `--base <branch>`, default empty, the base of the run's own repo.
  `--use <project>` fills it from the project when not given.
- `afm gc`: `--base` defaults to empty; the server resolves it as below.
- `--with-repo ...,base=<branch>` is unchanged; left out, that repo's default branch.

## Types (additive)

```go
// api.PlanOptions
Base   string `json:",omitempty"` // base of the run's own repo; empty: its default branch
Remote string `json:",omitempty"` // remote of the run's own repo; empty: origin

// plan.Plan
Base      string            `json:"base,omitempty"`       // the run's own repo's base, as resolved
RepoBases map[string]string `json:"repo_bases,omitempty"` // each other repo's base, by owner/name
```

`api.RunOptions.Validate` no longer requires `--base` (`--remote` still required).
`PlanOptions.WithProject` fills `Base` and `Remote` from the project's options.

## Function

```go
// sandbox.ResolveBase returns the base branch of the clone at dir on remote:
// base when given, else the remote's default branch (git ls-remote --symref
// <remote> HEAD, which asks GitHub; else refs/remotes/<remote>/HEAD).
// It checks the branch exists on the remote.
func ResolveBase(ctx context.Context, dir, remote, base string) (string, error)

var ErrNoBase = errors.New("no such base branch")
```

## Behaviour

- `afm plan` (and a run that makes its own plan) resolves every repo's base before the
  run is recorded or any agent runs, and records them in the plan (`Base`, `RepoBases`).
- A base that does not exist on the remote fails the plan, with an error wrapping
  `ErrNoBase` and the server's `ErrRefused`, naming the repo, the branch and the branches
  that do exist: `owner/name has no branch "main" on origin; its branches are master, dev`.
  No run is recorded, so nothing can be approved.
- A default branch that cannot be told (no remote HEAD) fails the plan the same way,
  asking for `--base`.
- `afm run` builds each repo on the base its approved plan recorded. A run whose own
  `--base` (or project base) differs from the plan's is refused, naming both, so the
  person plans again. A plan saved before bases were recorded resolves them at run time.
- `afm gc` and `afm stack try` with no base resolve the default branch the same way.

## Builder tools

A pack's `[build] builder_tools` lists extra tools every builder of a run may call, such as a
read-only query of a staging database:

```toml
[build]
builder_tools = ["mcp__postgres-stage__query"]
```

- One tool per entry. Accepted: one MCP tool named in full (`mcp__<server>__<tool>`) and
  narrow Bash patterns (`Bash(psql --version)`). Refused at pack load and by `afm pack check`,
  naming the entry: anything else (`Write`, `Edit`, a bare `Bash`, `WebFetch`), a whole server
  (`mcp__<server>`, `mcp__<server>__*`), afm's own `mcp__afm` tools, an MCP tool whose name says
  it writes or runs what it is given (`execute`, `run`, `eval`, `shell`, `start`, `insert`,
  `update`, `delete`, `create`, `write`, `add`, `move`, `rename`, `upload`, `push`, `merge`,
  `fork`, `comment` and the like, as words of the name, so `push_files`, `merge_pull_request`
  and `move_file` are refused), and a Bash pattern `[review] gate_tools` or a
  run's `--builder-allow` would refuse (writes, git, shells and wrappers, a wildcard command,
  chaining or redirects).
- `afm pack check` prints the effective list: `Builders may call: <afm's own tools>, <builder_tools>`.
- Types: `pack.Pack.Build.BuilderTools`, copied to `api.RunOptions.BuilderTools` (`json:"-"`,
  never sent) and to every lane. `builderArgs(allow, packTools)` adds them after the run's
  approved patterns; QA and the reviewer never get them.
- MCP servers: each builder session's `--mcp-config` holds afm's hub and the operator's own
  servers the listed tools belong to (`claudecli.HubConfig.BuilderServers`), found as Claude Code
  would load them for the repo: the repo's local scope in `~/.claude.json` (or
  `$CLAUDE_CONFIG_DIR/.claude.json`), then the repo's `.mcp.json`, then the operator's user
  scope. `--strict-mcp-config` stays, so no other server loads, and only the listed tools are
  allowed.
- Gate servers: the reviewer that runs a pack's `[review] gate_skill` gets, the same
  way, exactly the operator's servers its `gate_tools` name (`claudecli.HubConfig.GateServers`),
  and no builder's. QA, and a reviewer of a pack with no `gate_skill`, get no operator server.
- Missing: a server named in `builder_tools` or `gate_tools` that the operator has not added is
  logged and, at run start, put to the operator as an operator decision (asker `afm`, question
  starting `The pack names an MCP server you have not added: <server>`, naming the setting),
  once per run, holding no ticket (`scheduler.Config.MissingServers`).
- Unreachable: a builder or gate reviewer with such servers also runs afm's
  `post-tool-use-failure` hook on failed MCP calls. A call of one of its non-afm MCP tools that
  fails, or answers, with a connection error (refused, reset, timed out, no route, unknown host,
  a server the CLI says `is not connected`) is told to the agent as unreachable (a builder is
  advised to report blocked naming it, the reviewer to report what needed it as not run) and
  recorded as a `tool_unreachable` event on the ticket, with its `server`. The ticket's next
  stall reason ends with `pack tool <tool> was unreachable (<error>)` for each recorded since its
  last stall, and a gate that passed anyway does not ship it.
- Held for the operator: such a stall is held (stall kind `mcp`) on one operator decision per
  server for the run, not one per ticket: question `An MCP server the pack names cannot be
  reached: <server>. Turn on your VPN and the <server> MCP server, then answer Done, retry.`,
  options `Done, retry` (recommended) and `Leave the tickets held for now`. Each further ticket
  that meets the server joins its hold. `Done, retry` resumes every ticket it holds; afm also
  answers it by itself once `claude mcp get <server>`, run in the repo every minute, says the
  server connected (at most twice per server in a run, as a server can start yet still not reach
  its host).
