# afm guide

The full guide to running AgenticForeman. For what afm does, see the [README](../README.md).

## Install and run

afm needs, on the machine that runs it:

- Go 1.25 and git.
- Your own `gh` login (GitHub CLI), used to open pull requests, check CI and, with no pack, read and
  write the tickets, which are the repository's own GitHub issues (see [Tickets as GitHub
  issues](#tickets-as-github-issues)). Branches are pushed with git through your own remote.
- `LINEAR_API_KEY` in its environment only when a [pack](#packs) keeps the tickets in Linear.
- Your own `claude` login (Claude Code CLI), used by every agent. afm never reads or copies either login.

Install the newest release whose CI passed. afm runs only from a tagged release, never from a
branch it is changing, so the first install builds from a clone of this repository:

```sh
git clone git@github.com:DesiPwr/agenticforeman.git
cd agenticforeman
go run ./cmd/afm self-update --github-repo DesiPwr/agenticforeman
```

This installs `~/.afm/bin/afm`; put `~/.afm/bin` on your `PATH`. The build includes the web UI, so it
needs Node.js and npm; without them self-update stops before installing anything. `--no-ui` installs
afm without the UI instead, serving the API alone. `afm version` says whether a binary carries the UI.
Later updates run from the same clone:

```sh
afm self-update --github-repo DesiPwr/agenticforeman
```

How a release is tested: CI runs on the commit when it lands on main, and the `v*` tag on that
commit reuses that run rather than running CI again. self-update looks up CI by the tag's commit and
installs only when that commit has at least one run and every run on it finished green.

Every afm command below is a call on afm's local HTTP API; the command line only sends it and
prints the answer. Start the API once, in its own terminal, logged in to gh, since the server is
what talks to GitHub, the tracker and the agents:

```sh
gh auth status
afm serve
```

With a Linear pack, export `LINEAR_API_KEY` in that terminal first.

It listens on `127.0.0.1:7765` only (`--addr` for another loopback port; `AFM_API_ADDR` tells the
commands) and answers only calls carrying the token in `~/.afm/api.token`, which it creates, readable
by you alone, on first start. It keeps its records in `~/.afm/afm.db` (`--store` for another file).
One server uses a store at a time: a second `afm serve` on the same store refuses to start and
names the first, so it cannot take the first's live runs for crashed ones.
Only `serve`, `servers`, `self-update`, `pack check`, `version`, `help`, and the `hub` and `hook` processes afm
starts for its agents run without the API.

Plan a project's tickets first. Run this in your clone of the repository the tickets change. The
architect agent reads the tickets and the repo, keeps the shared surfaces in `.afm/surfaces/<epic>.toml`
with the tickets they were proposed for (or uses the map already kept for these tickets; another epic's map
is never reused), and decides which tickets produce or consume each surface:

```sh
afm plan --project "AgenticForeman 0.1" --team ABC \
  --github-repo DesiPwr/agenticforeman
```

To build one ticket or a hand-picked few instead of every ready ticket, name them with `--ticket`,
repeated. `--project` then names the plan and may be left out: afm takes it from the tickets (their
project, or the epic they sit under) when they share one, and plans without one when they do not. A
key in another project or epic is planned when the tracker can read it, and the plan names its project. Each picked ticket gets the same checks
(criteria found, in the ready status, blockers), and the plan lists each one left out and why.
`afm run` then builds exactly those. The UI's New run form does the same: show a project's ready
tickets and pick some, or paste keys. A pack no longer needs its own "only these keys" filter set
when the server starts, which needed a restart to change:

```sh
afm plan --project "AgenticForeman 0.1" --team ABC \
  --github-repo DesiPwr/agenticforeman --ticket ABC-147 --ticket ABC-150
```

Check the plan (build order, foundation tickets, tickets waiting for a contract, conflict sets, and
the architect's reasons), then approve it. Both act on the named project's newest plan in that
repository, the one `afm run` builds; `--show` also prints the plan a run is building:

```sh
afm plan --show --project "AgenticForeman 0.1" --github-repo DesiPwr/agenticforeman
afm plan --approve --project "AgenticForeman 0.1" --github-repo DesiPwr/agenticforeman
```

Approving the plan, with `--approve` or on the UI's plan page, starts its run on the server with the
options the plan was made with: its repos and their base branches, its builder patterns and usage
limit, and `afm plan`'s `--builders`, `--base` and `--weekly-cap` (or a kept project's, with `--use`).
The plan page then links the running run. A plan made with `--approve-only` is only approved, and
`afm run` starts it:

```sh
afm plan --project "AgenticForeman 0.1" --team ABC \
  --github-repo DesiPwr/agenticforeman --builders 2 --approve-only
afm run --project "AgenticForeman 0.1" --team ABC \
  --github-repo DesiPwr/agenticforeman --builders 2
```

`afm run` starts the run on the server and prints its events here until it ends; Ctrl-C asks the
server to stop it and waits until it has. On a run that approving its plan already started, it
follows that run instead of starting another. It refuses a project with no approved plan; `--auto-approve-plan` plans if need be and
builds without waiting for approval. A ticket added after the plan was made is held, not built,
until it is in a newly approved plan. If an earlier server ended without saying (a crash), the next
`afm run` marks that run's building tickets interrupted and frees their leases.

| Flag | Meaning |
|---|---|
| `--project` | tracker project whose tickets to build: with no pack, a milestone of the repository (required without `--ticket`; with it, the tickets' shared project when left out) |
| `--team` | tracker team key, such as ABC (required): with no pack, the key prefix of the repository's issues, as in ABC-42 for issue #42 |
| `--github-repo` | GitHub repository as owner/name, where pull requests open (required) |
| `--ticket` | a ticket key to build, repeated for more; the approved plan must be of exactly these (made with `afm plan --ticket`), or `--auto-approve-plan` makes one |
| `--builders` | most tickets to build at once (default 4). A run starts with one builder and adds one every 30 seconds while a ready ticket waits |
| `--qa`, `--reviewers` | most QA and reviewer agents at once (default 2 and 1). The first starts when a build reaches it; another QA once a build has waited for QA over 5 minutes |
| `--max-agents` | most agents of all roles at once, the architect included (default 6) |

afm picks up tickets in Todo, builds each in its own git worktree under `~/.afm/worktrees`, runs
the repo's checks and a reviewer agent, then pushes and opens a pull request. The checks are the
`--check` flags given, else the pack recipe's checks for the repo, else `make lint` and `make test`
when the repo's Makefile has both; with none of these afm refuses to start and names what is missing.
Builders never change a repo's Makefile, CI, linters' config or README to make the checks pass unless
the ticket asks; the gate holds such a change as a must-fix. A person
merges; afm then moves the ticket to Done. afm writes no ticket comment when a pull request opens or
merges. A build that changes no file opens no pull request and moves the ticket nowhere: it is held,
and one inbox item carries the builder's report and asks whether to build it again. `afm run -h` lists the other flags (states, checks,
time caps, model). While it runs, the server polls GitHub for approvals, finished checks and merges once per
`--poll` interval, with conditional requests that cost nothing against the rate limit until something
changes, and backs off when GitHub limits it.

Merge a ticket's pull request in one command. afm first re-checks that it is approved, that its checks
passed, that QA and review left no must-fix finding, that GitHub says it can merge, and that every
ticket producing a surface it consumes has merged; it refuses otherwise, saying what it waits on, and it
never rebases or force pushes. It names the repo, pull request and title and asks you to confirm
(`--yes` confirms without asking):

```sh
afm merge --github-repo DesiPwr/agenticforeman ABC-15
afm merge --epic ORBIT --ready
```

It merges with the repo's own method (a squash where the repo allows one, with the commit subject the
conventions set) as you, and records who merged. It merges in the newest run with a pull request for
the ticket (`--run <id>` for another run, and `--github-repo` when tickets of more than one repository
share a key). `--epic <key> --ready` lists every ready pull request of the epic's tickets across its
repos, asks once, then merges them one at a time in build order, stopping at the first that fails. The
epic page in `afm ui` shows the same list as Ready to merge, with a Merge button on each ready one.

A person may decide to merge a ticket before one it merges after, for example to break a circular wait.
`afm merge <ticket> --ahead-of-order "<why>"` merges a pull request whose only wait is its merge order (a
ticket it merges after has not merged, or it waits its turn in the line); a draft is marked ready first.
Every other check still applies. afm records who merged it, why and the tickets it went ahead of, as a
`merged_ahead_of_order` event in the run, and those tickets merge later as normal. Without the flag the
refusal is unchanged and ends naming the flag.

A pull request is ready only when its CI passed on a head that holds its base branch's current tip.
After each merge afm asks GitHub to merge the new base into every other open afm pull request of that
repo, and each waits for its CI on the new base before it is offered again. A red base branch stops
every merge into that repo, with a notice in the inbox and on the epic page naming the afm merge that
turned it red, until its CI is green again.

When a pull request's CI fails for real, afm resumes the builder in a CI fix round. The round gives
the builder, for each failed check, its log's failed step (and that of the jobs that failed with it in
the same workflow run): the step holding the job's first `##[error]` line, with the steps after it, such
as uploads and cleanup, left out. A step too long for the prompt keeps the lines around its
first failure marker (`--- FAIL`, `FAIL`, `Error:`, `✘`, `panic:`, `DATA RACE`) and its last lines, with a note naming
the lines cut. The builder reads more of any of those logs with the hub's `ci_log` tool, by line range
or search text, without `gh`; it reads only its own pull request's checks. The round also gives what the
check's author wrote on the pull request since the head commit: its
comments, reviews and inline review comments, read with afm's own GitHub access, so a builder that may
not run `gh` still sees a review's findings. The author is the app that made the check run; for a
GitHub Actions job, whose workflow may write as any app whose token it holds, any bot counts. The newest
five are given, each cut at 8,000 bytes with a note naming the comment's link for the rest, and a note
when older ones were left out. A pull request with no such comment gives the builder the log as before.

Where every push dismisses approvals, bringing each open pull request up to date after every merge means
approving each again. With `merge_order = "in_order"` (in the pack's `[review]`, or a project's
`MergeOrder`) builders, QA, review and CI still run in parallel, but per repo only the next pull request
in build order is brought up to date, marked ready for review and asked for approval; the others stay
drafts, waiting in the inbox as "waits its turn to merge (N ahead)". When the next merges, the one
behind it is updated, waits for its CI, then is marked ready and asked. Only pull requests moving
toward merge hold a place in the line: a ticket that is held, stalled, queued or blocked without a pull
request, waiting on a decision, or whose CI failed steps out of it until it moves again, then rejoins in
build order. One behind it goes ahead unless it builds on it (a blocker, or a contract it writes),
shares a surface of the plan with it, or changes one of its files; then it waits, saying which ticket
and why. So one stuck ticket never stops the line. A pull request that uses a contract another open one
writes, or that another blocks, comes after it in the line, whatever the build order, and waits naming
it, so the next in line is never one `afm merge` would refuse. Pull requests that use each other's
contracts (a contract cycle) could never merge after each other, so one whose CI passed on the current
base tip goes first, as it cannot depend on code the other has not merged: the one earlier in build
order when both qualify, while the other waits naming it and follows after its update. Where none is
green on the current base they wait and say so. `afm plan --show` and the plan page flag such pairs
when the plan is made, so one can be split before building. A pull request that waits on a held ticket
which is itself held until that pull request merges (by its hold, or by the answer to a decision about
it) is in a circular wait: the inbox and Home say so, naming both tickets and the contract, and offer the
ways out, `afm merge <ticket> --ahead-of-order "<why>"` or `afm resume` for the held one. A base branch with a GitHub merge queue keeps order
itself, so there afm treats `in_order` as `any` (the default) and logs it once. The epic page and
`afm merge --epic <key> --ready` show each pull request's turn and who stepped out of the line, with why.

A repo with a Docker Compose stack names its files with `--compose`. Each ticket then gets its own
Compose project, `afm<run>-<ticket>`, with its own database and every port on a fresh `127.0.0.1`
port (also answered on IPv6 `::1`). `--setup-service` and `--setup` run a setup command, such as
migrations, on a network that reaches only that ticket's stack. The stack is removed once the pull
request opens; a stalled ticket keeps its worktree, a recovery ref and its stopped containers.

```sh
afm run --project P --team ABC --github-repo owner/name \
  --compose compose.yaml --setup-service app --setup "make migrate"
```

Tests that hard-code `localhost:5432` or `localhost:9093` cannot reach those fresh ports. For them,
`--stack-image` names a runner image (such as a Go toolchain) and puts every service of each ticket's
stack, and the runner, in one network namespace: inside it each service answers on `localhost` at its
own port and by its service name, and nothing is published on the machine, so stacks never clash and
never reach the operator's own dev services. `--stack-check` names checks the review gate runs there,
in the worktree, with a module and build cache shared across tickets. `--stack-test-command` lets the
builder and QA try one test there through afm's `stack_test` hub tool; agents never run docker
themselves. The stack has no route out unless `--stack-egress` is given, which also lets it reach
this machine's services. The stack's health, memory and the in-stack results show on
`GET /tickets/{key}` and `GET /resources`.

```sh
afm run --project P --team ABC --github-repo owner/name --compose compose.yaml \
  --stack-image golang:1.25 --stack-egress \
  --stack-check "cd tests/integration && go test -tags=integration -p 1 ./convoy/..." \
  --stack-test-command "go -C tests/integration test -tags=integration -run {test} {package}"
```

Builders may run `go`, `gofmt`, `make` and a few `git` commands. A repo with another toolchain adds
commands with `--builder-allow`, repeated, on `afm plan` (or a kept project). The plan shows them, so a
person approves them with it, and `GET /runs/{id}` lists them; `afm run` must give the same ones. Only
`Bash(...)` patterns are taken, and never one that could run git or a shell: `git push`, `git rebase`
and `git reset` stay refused whatever is added. QA and the reviewer get none of them.

The plan, `afm plan --show` and the UI's plan page mark each added pattern that lets a builder run any
program or fetch and run code, such as `Bash(npx *)`, `Bash(curl *)` or `Bash(node *)`, with a
one-line reason, and a run started with one says so in its log.

```sh
afm plan --project P --team ABC --github-repo owner/name --builder-allow "Bash(npm *)" --builder-allow "Bash(npx *)"
afm run --project P --team ABC --github-repo owner/name --builder-allow "Bash(npm *)" --builder-allow "Bash(npx *)"
```

A pack recipe's `builder_deny` goes the other way: Bash patterns its repo's builders and QA are
refused in every run, passed as disallowed tools, which no allowed pattern overrides, such as
`["Bash(make plan*)", "Bash(make apply*)", "Bash(aws *)"]` for a repo whose make targets change real
infrastructure. It holds for a repo held with `--with-repo` too, and the plan, `afm plan --show`
and the plan page list it.

A ticket built on a worker machine gets the same: the grant carries the run's and the recipe's
`builder_allow`, the pack's `builder_tools` and the recipe's `builder_deny`. The worker checks each
pattern again with its own afm and, if it will not take one, refuses the ticket, which the conductor
then builds. An MCP tool in `builder_tools` works there only if the worker's owner has added its
server (`claude mcp add`); without it the worker's log says so and the tool is missing from the
builder.

A repo with no recipe and no `make lint` and `make test` targets gets its checks from `--check`,
which `afm plan` also takes and records with the plan; a repo held with `--with-repo` takes its
own as `check=`, repeated: `--with-repo owner/gitops=../gitops,check="make lint",check="make test"`.

### Following and steering a run

A run can also start in the background, with nothing following it:

```sh
afm start --project "AgenticForeman 0.1" --team ABC \
  --github-repo DesiPwr/agenticforeman --builders 2
```

`afm start` takes the same flags as `afm run`. Then, from any terminal:

```sh
afm status
afm status --epic SHOP-1
afm watch
afm inbox
afm questions
afm decide 3 1 "ship it as v3"
afm say builder-1 "use the existing migration helper"
afm approval request ABC-20 --reviewer octocat
afm report
afm top
afm stop
afm gc --dry-run
```

`status` shows the latest run's tickets (`--run <id>` for another run; every command but `start`
and `gc` takes it). `TO_PR` is the time from a ticket's start to its pull request opening; `ELAPSED`
also counts the wait for a person to merge it. `watch` follows the run's events live (the API's
`GET /events`, server-sent events), and stays on the run it opened on even when a newer run starts.
`afm timeline ABC-20` prints one ticket's steps oldest first (`GET /tickets/{key}/timeline`), one per
line: the time, who did it (the builder, QA, reviewer, architect or DB agent, afm itself, or a person
by name) and what; `--follow` keeps printing new steps until the ticket is merged, held, stalled or
closed.
`inbox` lists agents' messages to you and pull requests waiting for you, after the decisions the
architect or the DB agent put to you, each with its options. Without `--run` it lists the items of
every running run on the server (pull requests ready to merge or waiting on review, held and stalled
tickets, questions and messages), the same set Home's "needs me" shows; with none running it lists the
newest run's. `--run <id>` lists one run's. `afm decide <id> <option> [note]`
answers one (`GET /decisions/open`, `POST /decisions/{id}/answer`); the tickets held for it then
start. An answer that would hold a ticket until another merges, while that other already merges after
it (it uses a contract the first writes, or the first blocks it), is refused, naming both tickets and
the contract, with the ways out: merge the other first with `--ahead-of-order`, or answer so the first
goes first. A run whose only tickets left wait for a decision keeps running, starting nothing, and
applies the answer as soon as it comes; the run board shows it as waiting for your decision. An
answer given after its run ended is applied by the next run in the repo, and `afm decide` and the UI
say which run applies it. An answer that holds a ticket until another ticket merges ("resume
ABC-66 only after ABC-70 merges", whether the architect reads it so or the option says it in those
words) links the other ticket as blocking it in the tracker and keeps the ticket held, showing
"waits for ABC-70 to merge (decision <id>)" on Home and in `afm status`. Once ABC-70's pull request
merges, by afm or by a person on GitHub, `afm serve`'s sweep (every five minutes) resumes the held
ticket as `afm resume` would, from its recovery ref, with the decision as its builder's note: nobody
has to resume it. If ABC-70 is closed without merging, the ticket stays held and Home says why;
resume it yourself once you decide. Every decision goes to your inbox first. One is also filed in the tracker
as a `Q:` ticket only when its asker names the requirement it would change (document, version,
clause) and says only the product owner can decide it, or when you ask: `afm decide ask <id>
["<one-line question>?"]` (or "Ask in the tracker" on its card). A filed ticket's title is `Q: ` and
a one-line question of at most 80 characters ending with `?`, written by the asker (or by you when
asking one that has none); the question in full goes in its description, and afm never cuts one
short. A comment on the ticket starting `Answer:` and naming an option counts the same as
`afm decide`, recorded as by the comment's author. The first answer stands; asking again names the
same ticket. `report` is the morning
report (`GET /runs/{id}/report`): first what needs you (pull requests to merge, held and stalled
tickets with why and the recovery ref their work is kept in, and unread questions), then each
ticket's time to pull request, review and CI rounds, cost and peak memory, then the run's totals
and its plan usage at the start and end. `afm report --markdown` writes the same page as Markdown
to paste into a chat. `afm report --week` (`GET /reports/week`) sums up every run that ended in the
last seven days (a run ends at its last event): first the held and stalled tickets still open, with
why, then each run, then the tickets merged, held and stalled, the median time to pull request, CI
fix rounds, cost at API prices and plan usage at the start and end of the week. A ticket counts once,
by where it stood in the latest run that had it. It takes `--markdown` too. Below the page, the terminal report adds the tokens (input, cache write,
cache read, output) and cost every agent turn used, as the Claude CLI reported them, per ticket
with each role's share, and each ticket's peak and average memory and CPU. `top` shows the CPU and memory each ticket (its agents and its
Compose stack) and each agent uses now, heaviest first, from the sample a run takes every 30
seconds (`GET /resources`). Above them it lists each plan usage window the Claude CLI reported,
with the model it covers, how much is used and the time left until it resets; a window with no
figure (once it has reset) says so rather than showing 0%. The week's figure is the server's own
`/usage` read, taken at most every ten minutes while anything asks, run or no run, and shown with its
age; a figure for a week that has reset is never shown, and `top` says usage is being read instead.
With no sample yet, `top` shows plan usage alone. `stop` stops a run the
server started. `gc` removes stalled tickets' worktrees once their keep period (`--keep`, default a
week) has passed, and keeps every ticket a running run is building. Each run does the same when it
ends, with `afm run --stalled-keep` (default a week); recovery refs and branches are always kept.

### Projects, settings and logs

A project keeps a repository's run options under a name, so runs and plans need only the epic:

```sh
afm project add afm --github-repo DesiPwr/agenticforeman --repo . --team ABC --builders 2
afm plan --use afm --project "AgenticForeman 0.1"
afm start --use afm --project "AgenticForeman 0.1"
afm project settings afm
afm project set afm max_agents=8 poll=30s
afm project set afm check="make lint" check="make test"
afm project history afm
afm project remove afm
afm logs
afm logs --ticket ABC-20
afm logs --session 0b1c2d3e
```

`project add` takes `afm run`'s flags, with their defaults, and `--pack <dir>` for a pack of the
project's own. A project cannot keep `--allow-dev-build` or `--auto-approve-plan`: each bypasses
one of afm's rules, so only the person starting a run gives it, on that run. With `--use`, the
flags given on the command line win over the project's, a zero or empty value included. A
project's settings are its pool sizes (`builders`, `qa`, `reviewers`), `max_agents`, `max_sandbox`,
`turn_timeout`, `check_timeout`, `review_rounds`, `poll`, `usage_max`, `weekly_cap`, and its
capacity: `load_cap` (0: the number of CPUs), `memory_floor_mb` (0: 1024) and `cpu_idle_floor`, a
percent of CPU idle under which no new ticket starts, in place of the load cap (0: off). On macOS the
load average counts threads waiting on disk and Docker's VM, so it can read busy while the CPU is
idle; `cpu_idle_floor` gates on the CPU itself. So on macOS a project that sets neither
`cpu_idle_floor` nor `load_cap` has a floor of 25; on Linux it has the load cap. A worker
is held to the same defaults by its own platform, whatever the conductor's: a macOS worker to the
floor of 25, a Linux one to its number of CPUs; no project setting changes a worker's. `cpu_idle_floor=0`
turns the floor off, and `cpu_idle_floor_off=false` goes back to the default. `afm run --continue <run>` also takes `--builders`,
`--max-sandbox`, `--load-cap`, `--memory-floor-mb` and `--cpu-idle-floor`. `project set` changes them while its
runs build: each run takes the change at its next scaler tick (every 30 seconds), with no restart,
and records a `settings_changed` event naming who changed what. Every change is also kept in the
project's history, whether or not a run is going, which `project history` prints. Two changes at
once never undo each other: one made against a stale read is refused, to be sent again. A value afm
cannot use is refused with the setting and the reason. `project set <name> check=<command>`,
repeated, replaces the project's checks; its next run, or a continue, takes them. `project set <name>
base=<branch>` changes the project's base branch, refusing one its remote does not have; a project
kept with no base reads with its repo's default branch and keeps it at its next change. `project remove`
removes a project and its history, refused while one of the server's runs builds from it. `logs` pages through the server's log lines for a run; `--ticket`
lists a ticket's agent sessions with their turns and cost, and `--session` shows what one session
wrote and which tools it called, as recorded.

### Runs across several repos

One run can build tickets that live in several repos, such as a backend and the web app that calls
it. The run's own repo is given as always (`--github-repo`, `--repo`); each other repo is one
`--with-repo owner/name=dir`, repeated, with `,base=`, `,remote=` and `,worktrees=` when they differ
from `main`, `origin` and a folder beside the run's own worktrees. `afm plan`, `afm run`, `afm start`
and `afm project add` all take it:

```sh
afm plan --project Checkout --team SHOP --github-repo acme/shop-api --repo ~/src/shop-api \
  --with-repo acme/shop-web=$HOME/src/shop-web,base=develop
afm plan --approve --project Checkout --github-repo acme/shop-api
afm run --project Checkout --team SHOP --github-repo acme/shop-api --repo ~/src/shop-api \
  --with-repo acme/shop-web=$HOME/src/shop-web,base=develop
```

A project keeps its repos, so a plan or run of it needs only `--use`; `--with-repo` given with
`--use` replaces the project's other repos for that plan or run:

```sh
afm project add shop --github-repo acme/shop-api --repo ~/src/shop-api --team SHOP \
  --with-repo acme/shop-web=$HOME/src/shop-web,base=develop
```

One architect plans every repo: it puts each ticket in the repo it changes, keeps a surface map in
each repo, and names a surface another repo consumes as `repo:name`, such as
`acme/shop-api:api`. Each ticket is then built in a worktree of its own repo, checked with
that repo's checks (a kept project of that repo gives them, else the run's), pushed to that repo,
opened as a pull request there, and waits for that repo's CI and merge. A web ticket that consumes a
backend's API starts as soon as the backend ticket freezes the API contract, without waiting for it
to merge, and its builder's brief carries the contract's text, since the contract file is not in its
worktree. `GET /runs/{id}`, `GET /runs/{id}/report` and the run board name every repo the run holds
and each ticket's repo; the terminal's `status` and `report` do not show them yet. A run with no
`--with-repo` is exactly a one-repo run.

### Trying a repo's stack

Before giving a repo real tickets, prove its ticket stack starts under afm:

```sh
afm stack try --repo ~/src/pipelines --recipe pipelines --base main
afm stack try --use afm --keep
```

`stack try` makes a throwaway worktree of the base branch, starts the ticket stack from the pack's
recipe (named, or the one for the repo's GitHub repo) or the stack flags given, runs the setup,
then every in-stack check and the plain checks, and tears it all down, even when a step fails or on
Ctrl-C. It uses the same stack code as a run, so a try that passes means a run's stacks will start.
It prints each step with its time and result and the stack's peak memory; for a failure, the end of
the failing step's output and the logs of the services that are down or unhealthy. `--keep` leaves
the stack and worktree up and prints how to reach and remove them. A try pushes nothing, creates no
remote branch (its local branch goes with the worktree) and never touches the tracker. It is also
`POST /stacks/try`, which streams each step as a server-sent event, and the web UI's Projects page has
a Try the stack button per project.

### Taking in a requirements document

`afm intake docs/prd-billing.md --epic ABC-10` stores a requirements document as clauses, so later
steps can trace to each sentence. Each sentence of a numbered requirement (a heading such as
`### 4.2.1 Totals`, or a line such as `4.2.1 The system ...`), including those in labelled lines
such as `**Scope:**`, nested lists and lettered items, is one clause, and each table row is one. A
clause's id names the document, version, requirement and sentence: `prd-billing@v1.3#4.2.1.s2`. The
version comes from the document (front matter `version:` or a `Version:` line) or `--version`; the
same document and version taken in twice is refused. The name comes from the file name, or `--name`.
Only Markdown is read for now.

```sh
afm intake list
afm intake show 3
```

It is also `POST /intake`, `GET /intake` and `GET /intake/{id}/clauses`.

`afm intake draft 3 --repo ~/src/billing` then reviews the document against the repo and drafts its
tickets. Review answers what a lookup can and raises the rest as questions, each with an owner,
options and a recommendation. Draft writes tickets shaped for parallel work (shared surfaces as
foundation tickets, everything else a consumer) and a ledger marking every clause carried, nothing
to build or deferred. Both run on afm's own built-in prompts through your Claude Code login, with
nothing else installed. Their files land in `~/.afm/intake/<id>/`, and afm refuses output missing a
required field, naming it (docs/design.md, Intake output contract). It is also
`POST /intake/{id}/draft`.

The work runs on the server: `afm intake draft` returns once it has started, and closing the
terminal does not stop it. `afm intake status 3` says `reviewing` or `drafting` and since when, and
`afm intake status 3 --follow` prints the agents' progress until the work ends. A review that fails
is recorded as failed with its error; run `afm intake draft` again to start it over. The UI's intake
page shows the same, live, and the header links any intake at work.

Drafting waits for people. Each of review's questions goes to the decisions inbox (`afm inbox`, the
UI's inbox) with its clause, options and recommendation, and `afm intake draft` stops there until
every one is answered with `afm decide <id> <option>`. `afm intake status 3` (`GET /intake/{id}/status`)
says which are open and who owns them. Run `afm intake draft 3` again once they are answered: the
intake remembers the repo it was reviewed against (give `--repo` only to change it; a delta and a
version taken in by following start with their previous version's or the follow's repo, and the UI
shows it next to "Review and draft"). Review is not run twice, and drafting reads each clause with the answers about it
(`afm intake show 3` lists them too).

A team with its own review or drafting skill can swap it in from its pack. Each key is optional:

```toml
[intake]
review = "acme:req-review"       # a skill installed in your Claude Code
draft  = "acme:ticket-drafting"
questions = "tracker"            # also file review's questions in the tracker; "afm" (the default) keeps them in afm
```

With `questions = "tracker"`, each question is also filed as a question ticket (Jira's `Q:` tickets)
blocking the epic, and an answer given there as a comment starting `Answer:` is read back within a
few minutes and recorded as the decision.

A question review finds already open in the tracker (the review names its key, `tracker_key`) is
linked to that ticket rather than filed again, with either setting. `afm decide`, the inbox and the
intake page show the key and its link, and an `Answer:` comment there settles the decision just the
same, so nobody answers twice. An answer there that names none of the options is shown for a person
to pick. Answering in afm first leaves the tracker ticket as it is.

`afm pack check` fails, naming the skill, when one is not installed. A swapped-in skill is given the
same contract and must write the same files.

The clause ledger records which ticket carries each clause: `afm intake carry prd-billing@v1.3#4.2.1.s2
BILL-12`, and `afm intake show` lists the carriers beside each clause. `--remove` takes a ticket off
a clause's carriers; a clause left with none shows as uncarried.

Drafting keeps its tickets as drafts in afm (`GET /intake/{id}/drafts`), each with its summary, repo,
criteria, size, dependencies and the clauses it carries; nothing reaches the tracker yet.
`afm intake show 3 --ledger` (`GET /intake/{id}/ledger`) marks every clause carried (by which
draft), nothing to build, deferred with a reason, or uncarried, and flags a draft whose criteria keep
behaviour "unchanged" where a clause it cites changes it. While any clause is uncarried the intake
does not move on (`afm intake status 3` lists them). Carry it in a draft, or mark it:

```sh
afm intake mark prd-billing@v1.3#9.1.s1 deferred --reason "Exports wait for phase 2"
afm intake mark prd-billing@v1.3#2.s3 nothing --reason "Already true today"
```

A mark without a reason is refused.

A dropped draft that another depends on stops the tickets from being created. Remove the dependency
with an edit, or drop the other draft too:

```sh
afm intake drafts edit 3 D2 --title "Show totals" --criterion "Net" --not-depends-on D1
```

When a new version lands, `afm intake docs/prd-billing.md --epic ABC-10 --delta-from v1.3` compares it
with the kept v1.3, which must be the latest kept. It lists the clauses changed, added and removed;
unchanged clauses keep their ledger entries in the new version. Only the changed ones are drafted into
proposals: an edit to each ticket carrying a changed clause, a new ticket for a clause no ticket
carries, and a removal from each ticket carrying a removed clause.

Taking a version in changes nothing in the tracker. It reports, for each clause, the old and new
words, the tickets carrying it and a recommendation: **no work**, or a **new ticket**. No work means
only the wording changed (case, spacing or punctuation; a comparison or maths sign, a minus, a
percent or currency symbol, or a decimal point is part of the meaning), another ticket already carries the same
statement, the new version still makes a removed statement, the ledger marks it as nothing to build,
or the tickets carrying it are open, so approving edits them where they are. afm compares
words and the ledger here; it does not read the code to decide that something is already built. The
inbox has one item for the version: approving it approves every proposal, dismissing it (with a
reason) dismisses them all. Each proposal can also be decided on its own, which moves the ledger to
the new version. Approving a new ticket creates it, or names a ticket that already carries the
clause.

When later versions were taken in before a proposal is approved, the ticket does not stop at the
proposal's version. Where the clause says the same from there on, approving takes the ticket
straight to the latest version. Where it was changed or removed again, the ticket is carried up to
the version before, and the next proposal, for that step, is added to the later version's intake;
`afm intake approve` names it. Once none waits, `afm plan` no longer leaves the ticket out for that clause.

```sh
afm intake proposals 4
afm intake approve 8
afm intake approve 9
afm intake approve 9 --ticket BILL-20
afm intake dismiss 10 --epic ABC-10 --reason "Covered by BILL-21"
afm intake dismiss --all --epic ABC-10 --reason "v1.4 was withdrawn"
```

A proposal can be dismissed instead, with a reason; nothing is written to the tracker. A new version
of a document none of whose clauses a ticket carries yet is taken in whole rather than as a delta, so
it proposes nothing: it is drafted as a first version is, and the old version's drafts not yet in the
tracker are dropped. Drafting a version closes, as superseded, each open new-ticket proposal for a
clause one of its drafts carries or marks nothing to build or deferred, naming the mark and its
reason. Approve all skips, closing as superseded, a new-ticket proposal whose clause a ticket already
carries or the ledger marks. `afm serve` closes any such proposal left open when it starts. A delta
proposes no ticket for a marked clause whose words changed only in case, spacing or punctuation; the
mark moves to the new version.

Nothing is written to the tracker before an approval. An open ticket is edited in place:
it gets a comment naming the document, the version and the clause with its old and new wording, and
for an edit its acceptance criteria and clause id are rewritten and read back as intake's create does
(a failed read-back is reported and left for a person). For a removal the comment proposes dropping
the criterion that carried the clause; nothing is deleted.

A builder at work on the ticket, or queued to be, is also told what changed. Where work is under way
and no builder can be told (its pull request is in review, or afm's run ended or holds it with the
work unmerged), the ticket is not edited: approving creates a follow-up ticket carrying only the
change, which waits for it, and a comment on the ticket names it. A finished ticket (done, in a QA
status other than a failed one, or merged by afm and not since moved back to the pack's ready,
building, review or QA failed status) is not moved, edited, commented on or resumed: approving
creates the follow-up alone.

When the pack files review questions as tracker tickets, a new version's questions stay in afm's
inbox until the version is decided, and are filed after that.

A ticket created for a new version goes under the epic and to the epic's assignee. When the epic has
no assignee, cannot be read as a ticket, or the tracker cannot assign, the ticket is left unassigned
and the answer says why.

Until then `afm plan` leaves out any ticket carrying a clause that is not at its document's latest
version, naming the clause, and refuses a plan of picked tickets when none is left.

#### Following a document in git

Requirements documents kept in a git repository can be followed, so afm takes in each new version
itself (the UI's Intake page does the same):

```sh
afm intake follow ~/src/product/lookup.md --epic ABC-10 --repo ~/src/billing
afm intake following
```

`--name` sets the document's name in clause ids, which is otherwise taken from the file name.

The path is a Markdown file in a git working copy on the server's machine whose branch has an
upstream. While `afm serve` runs it reads each followed document every 30 minutes (`afm serve
--follow-every 10m`, or `follow_every = "10m"` in the server's `servers.toml` entry, sets another):
it runs `git fetch` with the operator's own git and credentials, never asking for a password, and
reads the file at the upstream branch. It never checks out, merges, commits or pushes, so the working
copy is left as it is. Following a document reads it once at once.

When the version the document states differs from the latest taken in, afm takes it in as a delta of
that version (or whole, when none is), then reviews only its changed and added clauses, as `afm intake
draft` would, in the repo given at follow time. The inbox gets one item per new version: the document
and version, how many clauses changed, were added and were removed, the proposed edits and new
tickets, the open questions, and the intake to open. It stays until review is done, every question is
answered and every proposal is approved.

A read that finds the same version takes nothing in. A failed read (the fetch, or a document with no
version line) takes nothing in either; `afm intake following` shows when the repository was last read
and why the last try failed. A document whose text changed but whose version line did not is
reported as "changed without a new version", there and in the inbox, and is not taken in.

A version taken in whole is reviewed and then drafted. A delta's item lists the report above and
offers approve and dismiss; it stays, even with nothing proposed, until a person decides, there, with
the epic's "Approve all", or with `afm intake dismiss --all --epic <key> --reason <why>`. An epic set
to apply changes without asking decides for itself.

#### Intake by epic

The UI's Intake page starts an epic from two inputs, the epic key and the PRD's path, and does the
rest: it follows the PRD, reviews and drafts it, waits on review's questions (answering the last one
resumes drafting), and shows every draft and change across versions in one list with "Approve all".
Each new version proposes an edit for an open ticket and a new ticket for one finished, or under way
where no builder can be told. An epic set to "Apply PRD changes without asking" (off unless a person turns it on) applies
those at once and lists what it did.
Once every draft is created, "Start building" plans the epic's tickets as one run across their repos
and opens the plan for approval; nothing builds until a person approves it, and approving it starts the
run. The first build keeps a project and its builders and usage limits for later builds, and tickets
later versions add are offered as "Build N new tickets". The stage reads built, and following stops by
itself, once every ticket of the epic is done (merged, or in the tracker's done or a QA-passed status);
it can be restarted. See [docs/ui/intake.md](ui/intake.md). `afm epic start <key> <prd>` does the
same from the command line.

A team that reviewed its PRD and wrote the epic's tickets itself starts the epic with "Tickets already
exist" (`afm epic start <key> <prd> --existing`). afm then takes the PRD in as the tickets' baseline
without review or drafting, creates nothing, and links each ticket in the epic's tracker project to
the clauses it carries: those its description names (clause ids under "## Requirements", or
requirement numbers such as "Requirement 4.2"), else those the drafting agent finds by reading it,
changing nothing. Clauses no ticket carries are listed on the epic's page, not drafted. The epic is
ready to build at once, and from the next version on its PRD is followed as for any epic: a changed
clause proposes an edit to the tickets linked to it, or a new ticket when none is. Tickets added to the
epic in the tracker later are picked up at the next read.

### The web UI

`afm serve` also serves a web UI at `/`, which reads only afm's API. Build it once into the binary;
this needs Node 24 or later on the build machine only, never to run afm:

```sh
make web
make build
```

`make web` writes the app into `internal/webui/dist`, which `make build` embeds. A binary built
without it still serves the whole API and says at `/` that the UI is missing. Then open it,
with the server running:

```sh
afm ui
```

`afm ui` asks the server for a one-time link, good once within two minutes, and opens your browser at
it (or prints it if no browser opens). The server swaps the link for a cookie on `127.0.0.1` that
scripts cannot read and other sites cannot send, and the browser stays signed in for a week, across
server restarts. It signs the browser in as you (`$USER`), so decisions you answer and plans you
approve there record your name. `afm serve --name` sets the name the UI shows for the server (default the machine's
host name). The design is in [docs/ui](ui/README.md); `make web-check` runs the app's lint, type
check and tests.

### More than one server

To run a second server, for example a team's with its pack beside your own, name each in
`~/.afm/servers.toml`. The names are yours to choose:

```toml
[servers.team]
addr = "127.0.0.1:7766"
token_file = "~/.afm/team/api.token"
pack = "~/packs/team"            # optional, for starting it
store = "~/.afm/team/afm.db"     # optional, for starting it
env_file = "~/.afm/team/env"     # optional KEY=VALUE lines set before it starts
follow_every = "30m"             # optional: how often followed documents are read
bin = "~/.afm/team/bin/afm"      # optional: its own afm binary (default ~/.afm/bin/afm)
channel = "proven"               # optional: latest (the default) or proven
```

Then start it, open its UI, and call it by name:

```sh
afm serve --server team
afm ui team
afm status --server team
afm servers
```

`afm serve --server team` fills in `--addr`, `--store`, `--token-file`, `--pack` and `--name` from
the entry (a flag given on the command line still wins) and sets the keys in `env_file`, which win
over the shell's. Every command that calls a server takes `--server <name>`, and
`export AFM_SERVER=team` does the same for a shell; `AFM_API_ADDR` and `AFM_API_TOKEN_FILE` still win
when set. An unknown name lists the known ones. `afm ui` with no name opens the default server, as
before. `afm servers` lists each named server, whether it is up, its version and its UI address. The
UI's header shows the server's name and links to the other named servers that are up; a browser not
yet signed in to one lands on a page naming the `afm ui <name>` to run.

#### Release channels

Every server runs `~/.afm/bin/afm` unless its entry names a `bin` of its own, and plain
`afm self-update` replaces that one binary for all of them. To keep a busy team's server on a release
that has proven itself while another server tries the newest, give each its own `bin` and put the
team's on the `proven` channel:

```sh
afm self-update --github-repo DesiPwr/agenticforeman --server me
afm self-update --github-repo DesiPwr/agenticforeman --server team
```

`--server` installs into that server's binary only, then restart it. A `latest` server (the default)
takes the newest tag whose CI passed, as plain self-update does. A `proven` server takes only a release
that a latest server on this machine has run for at least 24 hours, with at least one run finished
and no run ended stalled or on an afm error since it took that release; otherwise self-update says
which of those is not met and installs nothing. It asks each latest server, so they must be up. A
proven server may not share its binary with a latest one, and plain self-update refuses the binary a
proven server runs. `afm serve --server team` runs the server's own binary, `afm servers` shows each
server's version and channel, and `afm setup --server team --check` reports a proven server more than
one release behind its latest servers, with the command that would update it.

### Setting a server up

`afm setup` walks what a server needs and says, item by item, whether it is done, missing (with the
exact command or instruction that fixes it), fixed, or a to-do only you can do:

```sh
afm setup --server team --pack ~/packs/team
afm setup --server team --check
```

The first checks, offers fixes, writes `servers.toml` and offers to start the server; the second
only reports, and exits 1 when anything is missing.

It checks afm's own needs (git, the Claude Code CLI logged in, `gh` logged in, and for a pack with
stack recipes, that `gh` reaches each recipe's repo and Docker runs with memory for the stacks), the
tracker's key, the pack's own checks, and every `[[setup]]` step the pack declares. A step with a
`check` is done when that command succeeds, and one with `env`, `path` or `image` when that variable,
path or local Docker image is there; with a `fix` too, afm offers to run it and checks again. A step
with only `instructions` is a to-do. `--check`, and the UI's Setup page, run every check at once. Checks run in the pack's directory with the server's
environment file; their output is never shown or kept, and they get no input, so nothing asks for a
credential in the terminal. A missing key says where to put it, such as the server's `env_file`.

With `--server`, setup writes the server's entry in `~/.afm/servers.toml` (a new one gets the next
free port from 7766 and its own token, store and environment file under `~/.afm/<name>/`), creates
the environment file mode 600, and once nothing is missing offers to start `afm serve --server
<name>` in the background (output in `~/.afm/<name>-serve.log`) and open its UI. `--check` changes
nothing, so `afm setup --server team --check && afm serve --server team` refuses to start a server
that is not ready. The UI's Setup page shows the same report for the server it is on.

A ticket's page is at `#/tickets/<key>` (add `?run=<id>` for a run other than the latest), or type
the key into the search box. It shows the ticket's timeline, its agents and their output as they
work, each CI round, the QA, review and CI findings with whether each was fixed, cost by role, and
any steps the ticket's description lists under an "After merge" heading. Message the builder sends
through `POST /agents/{name}/messages`, as `afm say` does, and is offered only while someone works on
the ticket; otherwise the page says why not, and offers Resume with a note for a held or stalled one.

### Approving drafts and creating the tickets

An intake's drafted tickets wait in afm until a person decides on each; nothing reaches the tracker
before that. With a pack's `[approval] drafts = "auto"` they are approved as they are drafted.

`afm intake drafts 3` lists each draft with its state, ticket and clause ids. `drafts approve` with
draft ids approves just those; with none, it approves every draft that still waits. (`afm intake
approve` approves a delta's proposal, as before.) The UI's intake page does the same with "Approve
all": it asks first ("Create 25 tickets in ABC-8?"), leaves dropped drafts as they are, and shows
the keys created and any ticket held, with why.

```sh
afm intake drafts 3
afm intake drafts edit 3 D2 --title "Show totals" --criterion "Net, tax and gross show"
afm intake drafts drop 3 D4
afm intake drafts approve 3 D1 D2
afm intake drafts approve 3 --team ABC
```

Once no draft waits, afm creates the approved ones in the epic's project, in the pack's ready status,
dependencies first, links each to the tickets it depends on, and reads each back. A ticket whose
criteria or clause ids the read-back cannot find is reported as held, with what is missing, and the
command fails, so a person fixes it in the tracker. Each description lists its clause ids under a
`## Requirements` heading, and each created ticket is recorded in the clause ledger against the
clauses it carries (`afm intake show 3 --ledger`). The command ends with the `afm plan --project
<epic>` line that plans them. `afm intake drafts create 3` retries after a failed try, keeping what
was already created. `--team` and `--pack` default to the server's pack.

It is also `GET /intake/{id}/drafts`, `PUT /intake/{id}/drafts/{draft}`,
`POST /intake/{id}/drafts/{draft}/approve` and `/drop`, `POST /intake/{id}/approve` and
`POST /intake/{id}/create`; see [docs/contracts/intake-drafts.md](contracts/intake-drafts.md).

## Packs

A pack holds what is particular to one organisation, so afm itself holds none of it: which tracker
its tickets are in and that tracker's status names, the rules every agent follows, the plugins
agents load, and the setup a person does first. Packs live outside this repository. Start the
server with one:

```sh
afm pack check --pack ~/packs/acme
afm serve --pack ~/packs/acme
```

With no `--pack`, afm works as described above: the run's own repository's GitHub issues, the
status names the run's flags give, and no extra rules or plugins.

A pack is a directory:

| Path | Holds |
|---|---|
| `pack.toml` | the tracker, its status names and the setup steps |
| `rules/` | files of rules; each is added, in name order, to every agent's brief after afm's own. Hidden files (names starting with `.`) and empty files are skipped, and the rules together may be at most 64 KiB |
| `plugins/` | Claude Code plugin directories, or symlinks to them; each is passed to every agent with `--plugin-dir` |

`pack.toml` fields:

| Field | Meaning |
|---|---|
| `[tracker] kind` | `github` (a repository's issues, see [Tickets as GitHub issues](#tickets-as-github-issues)), `linear`, `file` (Markdown files in a directory) or `command` (a program afm runs, see [docs/contracts/command-tracker.md](contracts/command-tracker.md)) |
| `[tracker] repo`, `prefix` | for `github`: the repository the issues live in, as `"owner/name"`, and the key prefix, as in `AFM` for `AFM-42`. `prefix` left out is made from the repository's name; `team` left out is the prefix, and must equal it when given |
| `[tracker] team`, `project` | where the checks list ready tickets; `project` may be left out |
| `[tracker] program`, `args` | for `command`: the program, relative to the pack or absolute, and its arguments |
| `[tracker] dir`, `prefix` | for `file`: the tickets directory and the key prefix, as in `T-12`; `team` must equal `prefix`. Ticket files may be in any status, not only the four below |
| `[tracker] ready`, `building`, `review`, `done` | the status names afm moves tickets to; each left out keeps afm's own (Todo, In Progress, In Review, Done). They replace the `--*-state` flags |
| `[tracker] qa_failed` | the status a tester moves a done ticket to when it fails QA, such as `"QA Failed"`. While `afm serve` runs, it notices such a ticket within five minutes, reads the comments made after its pull request merged (by their times on GitHub and Linear; with any other tracker, as those the ticket did not have when afm recorded the merge, which it keeps then; for a merge recorded before afm kept them, by an older afm's `Merged:` comment or the `command` tracker's `history`, and where none tells, it gives them all and says some are older than the merge), moves the ticket back to the ready status, and the next run builds it again: the same builder session when one was recorded, else a new builder, with the comments as its instruction, on a new branch from the base (`<branch>-qa1`, `-qa2`, ...) whose pull request names the one QA sent back. Left out, afm never does this. The tracker must read comments (GitHub, Linear and `command` do) |
| `[tracker] closed` | the statuses a ticket is closed in without its work done, such as `["WONT DO", "Duplicate"]`. A blocker in one will never merge, so it holds nobody: the ticket it blocks is ready, and its plan says the blocker was resolved without merging. A blocker in the tracker's done category holds nobody as before, and in Linear so does one in a state of the canceled type, named here or not. None may be a status afm moves tickets to. Left out, only those hold nobody |
| `[crew] builder_min`, `builder_max`, `qa_min`, `qa_max`, `reviewer_min`, `reviewer_max`, `max_agents` | the role pools' bounds and the cap on agents of all roles, as whole numbers; each left out keeps afm's own (builder 1 to 4, QA 0 to 2, reviewer 0 to 1, 6 agents). `--builders`, `--qa`, `--reviewers` and `--max-agents` replace the maximums and the cap |
| `[git] branch`, `pr_title`, `commit` | the shapes of branch names, pull request titles and commit subjects, as templates using `{type}`, `{scope}`, `{KEY}` (the key as the tracker writes it), `{key}` (lower case), `{summary}` and `{slug}`. Each left out keeps afm's own: branches `afm/<key>-<title slug>`, titles `<title> (<KEY>)`, and no commit shape. See [Git shapes](#git-shapes) |
| `[ci] reviews` | the checks that are reviews, such as `["requirements-review / Claude requirements review", "ai-review / Claude review"]`, as GitHub shows them (`workflow / job`) or by job alone. A failed review goes straight to a fix round, never a rerun, and the builder is given what the check's author wrote on the pull request since the head commit, as any CI fix round gives it, or, when that cannot be read, the newest comment or review a bot wrote while the check ran (its first 8,000 bytes), with its log's failed step. Left out, no check is a review |
| `[ci] no_checks_grace`, `allow_no_checks` | what afm does with a pull request whose head has no check at all, as in a repo with no CI workflow. While it waits, `afm status`, the ticket page and the timeline say "waiting for CI: no checks reported yet (N min)". After `no_checks_grace` (a duration such as `"10m"`, the default) afm records `ci_none` with the reason, then treats CI as passed when `allow_no_checks = true`, or else holds the ticket saying the repo reports no checks. A check that appears within the grace is waited on as any other. A project sets the same with `CINoChecksGrace` (over the pack's) and `CIAllowNoChecks` (either one allows it) |
| `[review] wait`, `reviewers`, `webhook`, `merge_order`, `update_branch` | how afm chases a pull request waiting on a person. `merge_order` is `"in_order"` to put a repo's pull requests to people one at a time in build order, or `"any"` (the default) to ask for each as soon as it is green; see `afm merge` under Usage. `update_branch` is `"always"` (the default) to bring every open pull request up to date whenever its base moves, or `"on_conflict"` to do so only when it conflicts with its base's newest commit or the base's ruleset requires up-to-date branches (strict status checks, or GitHub saying the pull request is behind). With `"on_conflict"` a green, approved pull request behind its base that merges cleanly is merged as it is, and its run's events say it merged behind by N commits with no conflict; with `merge_order = "in_order"` the next in line is put to people as soon as it is green, however far behind. Where every push dismisses approvals this ends the re-run and re-approve loop. When afm cannot read the ruleset it updates as always and logs why. `wait` is how long review stays required before afm asks reviewers, such as `"2h"` (the default); `reviewers` are asked when the repo has no CODEOWNERS for the pull request's files, as logins or `org/team`; `webhook` is a Slack or Google Chat incoming webhook (an https URL; both take `{"text": ...}`) told once of each pull request waiting on a person. afm posts to one webhook at most once a second, across all runs and projects on the server, queuing the rest; a `429 Too Many Requests` is posted again after its `Retry-After` (5 seconds when it gives none), up to three times, and a post that still fails is logged and tried again on the next sweep. A run's or project's settings come first |
| `[review] gate_skill` | the pack's own review skill, run as afm's review gate before every pull request in place of afm's built-in reviewer, named as Claude Code invokes it with its flags, such as `"team-review:branch-review --unattended"`. `afm pack check` refuses a skill no plugin in the pack's `plugins/` provides. The reviewer runs it on the ticket's worktree, adding `--base <branch>` (the ticket's base branch) when the line carries no `--base`, with the ticket's key and criteria, and reports its blocking findings as must-fix and the rest as should-fix, each with file, line and why. The skill's first-line marker (`<NAME>: <flags>`, such as `BRANCH-REVIEW: BLOCKING, NEEDS-DOC`) is recorded on the review event and shown in the ticket's timeline. A marker carrying `BLOCKING` with no must-fix finding, and a missing marker, are each a must-fix, so an unreadable review never passes. A review that says it could not run what it needed (a marker flag other than `OK` and `BLOCKING`, such as `NO-RUNTIME-PLAN` or `NEEDS-DOC`, or a report that tests or checks were not run) is recorded as incomplete on the review event and in the timeline; with no must-fix finding it holds the ticket for the operator with the reason "the review gate could not run: <what>" rather than passing it. Must-fix findings go to the builder's fix rounds as the built-in reviewer's do, and the skill runs again after each. The reviewer runs with the ticket's sandbox environment (its Compose project) and is told where the ticket's stack listens, as the checks are; when the run tests inside the stack (`--stack-test-command`) it may also run one test there through the hub's `stack_test`. Left out, afm's built-in reviewer runs |
| `[review] gate_tools` | extra tools the reviewer may use for `gate_skill`, one tool per entry: read-only MCP query tools (`"mcp__postgres-stage__query"`) and Bash patterns for the commands the skill runs, where `*` stands for any text, such as `"Bash(go test *)"`, `"Bash(go vet *)"`, `"Bash(go build *)"`, `"Bash(govulncheck *)"`, `"Bash(git diff *)"`, `"Bash(git log *)"`, `"Bash(git fetch *)"`, `"Bash(git -C * pull --ff-only)"`, `"Bash(go -C * vet *)"` (go in a module below the repo root) and `"Bash(gh pr view *)"`. Only these are added to the reviewer's own (reading files and git history, and invoking the skill). Refused, and named by `afm pack check`: a bare `Bash`, `Write`, `Edit`, `MultiEdit` or `NotebookEdit`; a pattern whose command or git subcommand is a wildcard (`Bash(*)`, `Bash(git *)`); a pattern that chains, redirects or substitutes (`;`, `&`, `\|`, `<`, `>`, `$`, backticks, parentheses); git commands that change the repo or its remote (`commit`, `push`, `reset`, `checkout`, `switch`, `restore`, `rebase`, `merge`, `tag`, `rm`, `mv`, `add`, `clean`, `stash`, `am`, `apply`, `cherry-pick`, `revert`, `branch`, `config`, `update-ref`, `worktree` and the like), and `git pull` without `-C`; git options that point it at another worktree or repo (`--work-tree`, `--git-dir`, `-c`, or any option before git's command but `-C`, `-P` and `--no-pager`) and a command that starts by setting an environment variable (`GIT_DIR=`); git options and remotes that make it run another program (`--upload-pack`, `--receive-pack`, `--exec`, `ext::` and `fd::` remotes), which could push; quotes and `#`, which the shell would read differently from afm's checks; commands that write files or run others (`rm`, `mv`, `cp`, `tee`, `find`, `sh`, `bash`, `xargs`, `env`, `curl` and the like); `cd`, `pushd` and `popd`, which would make later commands in a list run outside the directory afm checked; go commands other than `test`, `vet`, `build`, `list`, `version` and `doc`, with or without `-C <dir>`, and any other go flag before the command; a `go -C` directory outside the worktree under review (absolute or leading out of it in a pattern, where `*` is allowed and checked when the reviewer runs the command); and gh commands other than `view`, `list`, `diff`, `status` and `checks`, and `gh api`. A skill's own `allowed-tools` cannot widen this: the reviewer runs with the write tools denied, and afm's pre-tool-use hook refuses any reviewer edit and any shell command but `git diff`, `git log`, `git show` and the granted patterns. It reads the command as shell into its simple commands, and allows it only when each fits one of those and still passes the same checks, allowing it itself so Claude Code's own matching of a chain cannot refuse it. Commands may be joined in lists (`&&`, `\|\|`, `;`) and piped (`\|`) into `head`, `tail`, `wc`, `sort` or `grep` where those are granted (not `sort -o` or `--compress-program`), quote words with no expansion inside, and redirect stderr to stdout (`2>&1`) or any stream to or from `/dev/null`. Refused, naming the part: command and process substitution (`$()`, backticks, `<()`, `>()`), parameter and arithmetic expansion (`$VAR`, `${...}`, `$((...))`), any other redirect, here-documents, background jobs (`&`), subshells, groups, functions and other compound commands, backslash escapes, and in unquoted words a shell wildcard (`*`, `?`, `[`, `]`, `{`, `}`) or a `~` the shell would expand (at a word's start or after `=` or `:`; a pattern's own `*` is matching, not shell). So a wildcard cannot let in a push, a redirect, a go flag that writes a file (`-o`, `-coverprofile` and the like) or a `git -C` pull into the worktree under review. Needs `gate_skill` |
| `[review] gate_may_skip` | what `gate_skill` may report as not run without holding the ticket, as free text, such as `["round-memory write", "tickets.py", "/code-review", "/security-review"]`, for things the gate can never run by design (no write tool, no tracker credentials, nested review engines). afm splits what the review did not run into items (each marker flag other than `OK` and `BLOCKING`, each part of its `not_run` between semicolons or line breaks outside brackets, and each line of its report saying something was not run) and an item names an entry when every significant word of the entry appears in it, in any order. Case, punctuation, backticks, small words such as "the" and "not", common endings (-s, -ed, -ing, -en), a file extension such as `.py`, and words in a bracketed aside (which says why rather than what) are ignored, so `"round-memory write"` names "the round-memory file was not written" and `"tickets.py"` names "could not run `tickets`"; a hyphenated word stays one word. A review whose only not-run items each name an entry here, and none in `gate_must_run`, with no must-fix finding, passes; what it skipped is recorded on the review event (`skipped`) and shown in the ticket's timeline as "Not run, as the pack allows: <what>". Any other item still holds the ticket, with only the items that hold it as the reason; the hold lists each item matching no entry in either field as the review wrote it, with the `gate_may_skip` entry that would have matched it. Needs `gate_skill`; a blank entry is refused |
| `[review] gate_must_run` | what `gate_skill` must have run, such as `["go test", "make test"]`. A not-run item naming one of these, matched as `gate_may_skip` is, holds the ticket as incomplete even when `gate_may_skip` names it too. A hyphenated word stays one word, so `"make test"` does not name `make test-integration`. With neither field set, anything the review did not run holds the ticket, as before. When the run tests inside the stack (`--stack-test-command` or the stack recipe's `test_command`), the gate reviewer is told to run the ticket's integration tests through the hub's `stack_test`, as the builder and QA do, rather than report them not run. Needs `gate_skill`; a blank entry is refused |
| `[review] gate_ran_arg` | a flag, such as `"--ran-checks"`, with which `gate_skill` is told the checks afm already ran and passed, so it need not run them again. Before each gate run afm writes `ran-checks.json` in the ticket's gate folder, `~/.afm/gate/<repo>-<hash>/<key>/` (under `$AFM_GATE_DIR` instead when set), as `{"commit": "<sha>", "result": "passed", "checks": [{"name": "make lint", "command": "make lint"}]}`, listing only the checks that passed on the commit under review (a check that failed, or whose result is from another commit, is left out), and adds `--ran-checks <path>` to the skill's line, so a line `"team:review"` runs as `/team:review --ran-checks <path> --base main`. Left out, nothing is written or passed. Needs `gate_skill`; one word starting with `-` |
| `[review] gate_notes_arg` | a flag, such as `"--notes"`, with which `gate_skill` is given its notes folder, `~/.afm/gate/<repo>-<hash>/<key>/notes/` (under `$AFM_GATE_DIR` instead when set), where it may keep notes between its rounds on the ticket. Every gate skill gets the folder, named in its prompt, whether or not this is set. It is in afm's own folder, never the worktree, so it never reaches the pull request, and never under `.git`, where Claude Code refuses an agent's writes whatever its allow rules or hooks say; it survives fix rounds, the worktree being made again and afm restarting, and is removed when the ticket's pull request merges. The reviewer may write there and nowhere else: its allowed tools take an `Edit` rule for the folder alone, and afm's pre-tool-use hook refuses any other write. Needs `gate_skill`; one word starting with `-` |
| `[review] gate_with_qa` | `true` starts `gate_skill` as soon as the repo's checks pass, alongside afm's QA, instead of after QA. The ticket is ready only when both have finished; a must-fix from either goes to one fix round with both lists, and both run again after it. Default `false`. Needs `gate_skill` |
| `[review] gate_time_cap` | how long one `gate_skill` run may take, such as `"45m"`, not counting a wait for a free reviewer. A run past it is stopped and the ticket is held for the operator with one item, "the review gate could not run: it ran past its time cap of 45m0s and afm stopped it; it was running /<skill> on commit <sha> in round <n>, started <time>", rather than waiting on it. Left out, no cap. Needs `gate_skill`; a positive duration |
| `[review] qa_with_gate` | `false` leaves out afm's own QA step for tickets `gate_skill` reviews, for a pack whose skill already traces every criterion; the checks still run first. Default `true`: QA runs, as before. Needs `gate_skill` |
| `[build] builder_tools` | extra tools every builder may call, one tool per entry, such as a staging database's read-only query tool (`"mcp__postgres-stage__query"`). Only one MCP tool named in full and narrow Bash patterns are taken; `afm pack check` refuses, naming it, any other tool (`Write`, `Edit`, a bare `Bash`), a whole MCP server, afm's own tools, an MCP tool whose name says it writes or runs what it is given (`execute_sql`, `insert_row` and the like), and any Bash pattern that `gate_tools` or `--builder-allow` would refuse. `afm pack check` prints the effective list. Each builder session gets the operator's own MCP servers the tools belong to (as `claude mcp add` set them up for the repo or for every project), and no other tool of theirs. A call that cannot reach its service, such as a staging database with the VPN off, is told to the builder as unreachable, and the ticket's stall names the tool. See `docs/contracts/run-options.md` |
| `[disk] host_min_gb`, `docker_min_gb`, `floor_gb` | free disk space, in whole GB. No ticket's stack or check starts while the host disk has under `host_min_gb` (default 20) or Docker's disk under `docker_min_gb` (default 20) free: the ticket waits, shown as `low disk: N GB free` in the inbox. A running check that takes either disk under `floor_gb` (default 5) is stopped and its stack removed with its volumes. Docker's free space is read with `df` in a throwaway `busybox` container; when that fails, only the host is checked. `afm top` and the inbox show both |
| `[decisions] in_tracker` | the kinds of a run's decisions filed in the tracker as `Q:` question tickets: a list of `"product"` (requirements, scope, behaviour: what a product owner decides), `"ticket-request"` (a builder asking to file, move or split tickets) and `"operator"` (the build host, tooling, afm itself), or `"all"`. Left out it is none: every decision stays in afm's inbox (and the webhook, if any), but for one naming the requirement it would change that only the product owner can decide, which is filed whatever this says. A decision with no one-line question is not filed until one is written. `afm decide ask <id>` files any decision on request |
| `[approval] drafts` | `"human"` (the default): a person approves each of an intake's drafts before any is created in the tracker; `"auto"`: they are approved and created as they are drafted. See [Approving drafts](#approving-drafts-and-creating-the-tickets) |
| `[stacks.<name>] repo`, `compose`, `setup_service`, `setup`, `image`, `checks`, `setup_checks`, `test_command`, `egress`, `builder_allow`, `builder_deny`, `memory`, `prepare` | a stack recipe for one GitHub repo (`owner/name`), so the repo needs no afm setup of its own. `compose` is a list of Compose files, relative to the pack; the rest are the run options `--setup-service`, `--setup`, `--stack-image`, `--stack-check`, `--stack-test-command`, `--stack-egress` (`true` or `false`) and `--builder-allow`; `memory` is one stack's expected peak, such as `"6g"`; `setup_checks` are the `checks` that prepare the stack, run again on every new stack; `prepare` are host commands run in each new worktree before its builder; `builder_deny` are `Bash(...)` patterns the repo's builders and QA are refused in every run, which no run option overrides. See [Stack recipes](#stack-recipes) |
| `[[setup]] name`, `instructions`, `check`, `env`, `path`, `image`, `fix` | one setup step: what to do, in a sentence, such as "Configure the Atlassian MCP with your own login"; `check`, a shell command whose success means it is done; `env`, a variable that must be set in the server's environment (its `env_file`, then the shell that started it); `path`, a file or directory that must exist (from the home directory with `~/`, else from the pack's directory); `image`, a Docker image that must be in the local Docker, such as a stack's runner image; `fix`, a command `afm setup` may offer to run (needs a check). A step needs `instructions` or a check, and is done when every check it names passes. See [Setting a server up](#setting-a-server-up) |

```toml
[tracker]
kind = "command"
program = "bin/tracker"
team = "J"
ready = "To Do"
review = "Code Review"

[git]
branch = "{type}/{KEY}-{slug}"
pr_title = "{type}({scope}): {KEY} {summary}"
commit = "{type}({scope}): {summary} ({KEY})"

[ci]
reviews = ["ai-review / Claude review"]

[[setup]]
name = "Tracker token"
instructions = "Put your tracker token in the server's env_file as TRACKER_TOKEN."
check = 'test -n "$TRACKER_TOKEN"'

[[setup]]
name = "jq installed"
check = "command -v jq"
fix = "brew install jq"
```

### Git shapes

`{type}`, `{scope}` and `{summary}` come from a ticket title written as `type(scope): summary`, where
type is a conventional commit type (`feat`, `fix`, `docs`, `refactor`, `test`, `ci`, `chore`, `perf`,
`build`, `style` or `revert`). A title in any other shape has type `feat`, no scope (a `({scope})` in
the template is dropped) and the whole title as its summary. `{slug}` is the summary in lower case,
words joined by `-`, at most 50 characters and cut at a word boundary. With the example above, ticket
`J-7` titled `fix(unlock): Unlock keeps badge` builds on `fix/J-7-unlock-keeps-badge` and
opens `fix(unlock): J-7 Unlock keeps badge`. A branch template must hold `{KEY}` or `{key}`, so
each ticket has its own branch, and may not use `{summary}`, which holds spaces. With `commit` set,
each builder's brief states the shape, such as `type(scope): summary (KEY)`.

A repo that writes its conventions down needs no `[git]` section. At planning the architect reads the
repo's `CLAUDE.md` files and the operator's `~/.claude/CLAUDE.md` (with the files they import by
`@path` lines) and writes the branch, pull request title and commit templates they state into the plan,
each with the line it was quoted from. afm checks each quote is in the file named and each template is
valid, and asks again when not. The plan shows the templates, where each came from and every
ticket's branch and title, so a person approves them with it. Each shape CLAUDE.md does not state
comes from the pack's `[git]`, then afm's own. A run applies the approved shapes itself; no agent
chooses a branch or a title.

Before every push afm checks each new commit's subject (one not yet on the remote, merges aside)
against the commit template. A subject out of shape refuses the push, naming the subject and the
template. afm then undoes the commits from the oldest refused one, keeping their changes staged, and
the builder commits them again in shape, changing no file. After two refused rounds the ticket stalls.

A pack lists its own prerequisites as setup steps. `afm pack check` prints them and the branch, pull
request title and commit shape a sample ticket would get, then checks the
tracker answers a list of ready tickets in the ready status and knows every status name, and exits
non-zero naming each failure. `afm serve --pack` runs the same checks and refuses to start on a pack
that fails them. Only a `linear` pack needs `LINEAR_API_KEY`; a `github` pack needs gh logged in to
an account that can write the repository's issues.

### Tickets as GitHub issues

With no pack, or a pack with `kind = "github"`, a ticket is a GitHub issue, read and written through
your own gh login; afm never reads a token. Pull requests are never tickets.

- **Keys.** `AFM-42` is issue #42. With no pack the prefix is the run's `--team`, or, without one,
  the repository's name in capitals with everything but letters and digits taken out, from its
  first letter: `acme/my-web` gives `MYWEB`. A pack sets it with `prefix`.
- **Statuses.** An issue is only open or closed, so a status is a label: an open issue in In
  Progress carries `status: In Progress`. Moving a ticket swaps the label and takes off any other
  `status: ` label. The done status closes the issue as completed; a `closed` status closes it as not
  planned; moving out of either reopens it. afm makes each label the first time it needs it, so a
  fresh repository works. An open issue with no status label is in no status, so it is never built.
- **Ready tickets** are the open issues with the ready status's label, in the milestone named by
  `--project` or `[tracker] project` when one is given.
- **Priority** comes from the labels `priority: urgent`, `priority: high`, `priority: medium` and
  `priority: low`; none means no priority.
- **Epics and links.** A ticket's parent is its parent issue (GitHub's sub-issues). "A blocks B"
  is GitHub's issue dependency: B is blocked by A. GitHub has no related link, so afm comments
  `Related to #N` on each issue instead.
- **Questions** for a person are issues labelled `question`, under the epic and blocking the ticket
  that asked, assigned to the epic's assignee, else its author, else you.

With no pack, `afm serve` finds a ticket's repository by its key's prefix among the projects it
keeps (`afm project add`), so keep one project per repository whose issues afm reads. The full
contract is in [docs/contracts/github-tracker.md](contracts/github-tracker.md).

### Stack recipes

A repo with no Compose file of its own, or one whose owners do not want afm's setup in it, gets its
stack from the pack:

```toml
[stacks.pipelines]
repo = "acme/pipelines"
compose = ["stacks/pipelines/compose.yaml"]
setup_service = "app"
setup = "make migrate"
image = "python:3.12"
checks = ["pytest -m integration"]
test_command = "pytest {package} -k {test}"
memory = "6g"
```

A Compose file in the pack builds and mounts the ticket's worktree, not the pack: afm sets
`AFM_WORKTREE` to each ticket's worktree while Compose reads the files, and runs them with the
worktree as the project directory, so `build: ${AFM_WORKTREE}` and `${AFM_WORKTREE}:/src` both reach
the ticket's code. A run on the recipe's repo uses it, except where the run's own option gives a
field (`--compose`, `--stack-check` and the rest); egress is on when either turns it on. The plan
names the recipe and the `pack.toml` it came from. `afm pack check` checks each recipe: its files
exist, Compose resolves them with a placeholder worktree (so it needs Docker), and no service uses
the host network, runs privileged or publishes a fixed host port; it names each failure with its
recipe. A pack with no recipes behaves as before and needs no Docker to check.

`memory` is one ticket stack's expected peak, written as Docker writes sizes (`6g`, `512m`). afm
also keeps the peak of each stack it has measured for a repo, from `afm stack try` and from runs, and
plans for whichever is larger, the recipe's figure or the largest recent stack: those whose peak is
under 6 hours old and the 10 latest before them. So a larger stack counts at once, and an unusual one
is forgotten after 10 newer stacks. Docker on a Mac runs in a VM capped below the Mac's memory, so
before each ticket's stack a run reads Docker's limit and what running containers use (`docker
info`, `docker stats`), and the ticket waits, with the reason on the board, while its stack would
leave less than 512 MiB free. `afm stack try` and `afm pack check` warn when a recipe needs more
than Docker's whole memory, and say how to raise it.

`setup_checks` names which of `checks` prepare the stack, such as setup, migrate or seed:

```toml
checks = ["afm-dp-setup", "afm-dp-targeted"]
setup_checks = ["afm-dp-setup"]
```

A setup check's result holds for the stack it ran in, not the commit. afm runs the setup checks in
each stack as it comes up, on the server or a worker, before it records the stack healthy, so no
`stack_test`, `run_check` or gate check reaches a new stack first. The review gate counts a check
that already passed on the same commit without running it again, but it runs setup checks before
its other in-stack checks and never counts a setup result from another stack: one removed and
created since, or brought up on another machine. Other checks are still reused on the same commit;
each `check_reused` event names the stack its result last ran on.

`prepare` is a list of shell commands afm runs on the host, with its own permissions rather than
the builder's, in each new or resumed worktree before the stack comes up and before any builder
starts, such as fetching a git-ignored file the tests need with its checksum pinned:

```toml
prepare = ["mkdir -p lib && curl -fsSL -o lib/driver.jar https://example.com/driver.jar && echo '<sha256>  lib/driver.jar' | shasum -a 256 -c -"]
```

Each runs through `sh -c` in the worktree, with `AFM_WORKTREE` and `AFM_TICKET` set, in order; a
resumed worktree runs them again, so write them to be safe to repeat. A step that fails holds the
ticket for a person at once, with the step's output in the inbox, and no builder starts. A run or
project's own `Prepare` option overrides the recipe's.
