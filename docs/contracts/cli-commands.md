# Contract: cli.commands, several repos on the command line

Package `internal/cli` only. The types it sends (`api.RepoOptions`, `RunOptions.OtherRepos`,
`PlanOptions.OtherRepos`, `Project.Repos`, `api.ParseRepoSpec`) are api.backend v2's.

A run, a plan and a kept project may hold several repos. The run's own repo stays where it is
today (`--github-repo`, `--repo`, `--base`, `--remote`, `--worktrees`); every other repo is one
`--with-repo`. A command line without `--with-repo` sends exactly what it sends today, so a
one-repo run, plan or project is unchanged.

## Flag

`afm run`, `afm start`, `afm plan` and `afm project add` take

```
--with-repo <owner/name>=<dir>[,base=<branch>][,remote=<name>][,worktrees=<dir>]
```

repeated once per repo, each read with `api.ParseRepoSpec` into `OtherRepos`, in order. `<dir>`
and `worktrees` are made absolute before sending (the server may run elsewhere).

The requirement does not name the flag ("`afm run`, `afm plan` and `afm start` take several
repos, or a project's"); `--with-repo` is this contract's choice. If the architect rules a
different single flag for the commands, this contract adopts it.

## Usage errors (exit 2, message names the value)

- a value with no `=`, an owner/name that is not `owner/name`, an empty folder;
- an extra part that is not `key=value`, an unknown key, an empty value;
- a repo given twice, the run's own `--github-repo` included (when given on the line).

## With `--use <project>`

`--with-repo` given replaces the project's other repos for that run or plan (`OtherRepos` is
then sent); not given, the run or plan holds the project's (nothing is sent, the server fills
it in).

## Output

- `afm project list`: per project, one line: its name then each of its repos as
  `owner/name  dir`, all separated by two spaces. A one-repo project prints exactly as today
  (`name  owner/name  dir`).
- `afm project show <name>`: the project's JSON, which now includes `repos`.
- `afm project add` with `--with-repo`: as today's message.

No other command, flag or output changes.
