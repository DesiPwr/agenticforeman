# AgenticForeman

**A foreman for your coding agents.** Hand afm a backlog and it builds dozens of tickets at once,
across as many machines as you give it. It plans the work, runs a crew of coding agents, reviews
what they build, fixes its own CI failures and opens pull requests ready for a person to merge.

[![Licence: Apache-2.0](https://img.shields.io/badge/licence-Apache--2.0-blue.svg)](LICENSE)

```mermaid
flowchart LR
  T[Tickets<br/>GitHub Issues or Linear] --> P[Plan<br/>architect agent]
  P --> B[Build in parallel<br/>across many machines]
  B --> R[Review and QA<br/>gate agents]
  R --> PR[Pull request<br/>CI fixed by afm]
  PR --> M[You merge]
```

## What afm does

### Runs a lot of tickets across many machines
- **One conductor, many workers.** Each Mac or server you add joins the conductor by a link,
  offering its build slots, its repos and its hours, and builds the tickets it is granted.
- **You stay in charge of the fleet:** approve a machine with less than it offered, pause or drain
  it, or remove it and its tickets come back to the queue.
- **Figures per machine:** how long each ticket's steps took (stack, build, checks, review, pull
  request) and each machine's speed against the conductor.
- **Every machine runs at full tilt**, with many builders at once, each in its own git worktree and
  sandbox.

### Any agent, any model
- **Agents run through a runtime adapter.** The Claude Code CLI, under your own login, is the first.
- **Other models and CLIs are coming**, behind the same adapter, so a team can mix them in one run.

### Plans before it builds
- **An architect agent reads the tickets and the repo** and decides the build order: which tickets
  lay foundations, which share files, and which wait for another's API.
- **Shared surfaces become contracts.** A ticket that needs another's API starts as soon as that API
  is frozen, not when it merges.
- **You approve the plan** before a single line is written.

### Builds many tickets at once
- **Parallel builders** on every machine, each in its own git worktree and its own sandbox.
- **Runs across several repos**, such as a backend and the web app that calls it, in one run.
- **Respects the machine:** new work waits when CPU or memory runs short, and picks up again by itself.
- **Watches your plan usage:** set a usage limit and afm starts nothing new past it.
- **Agents coordinate** through afm's hub: they ask each other and you questions, and you can message
  any of them while it works.

### Reviews its own work
- **Every ticket passes a review gate** against its acceptance criteria and the repo's own checks
  before a pull request opens.
- **QA and reviewer agents** run alongside the builders.
- **Builders never weaken the checks** to pass them: a change to CI, linters or the Makefile that the
  ticket did not ask for is held as a must-fix.

### Keeps pull requests green
- **CI fix rounds:** when CI fails for real, the builder gets the failing step's log and the
  reviewers' comments, and fixes it.
- **Stays current:** after every merge, each open pull request is brought up to date and re-checked.
- **Guards the base branch:** a red main stops merges into that repo, and afm offers a fix ticket
  that builds first.

### Rules held in code, not prompts
- **A conductor runs the show.** It is plain code that owns everything that must always hold: who may
  run, resource caps, sandboxes, merge order and what reaches the tracker. Agents cannot talk it out
  of a rule.
- **Each agent works in its own sandbox** and git worktree, with only the tools its role allows.

### Leaves the decisions to you
- **afm never merges on its own.** `afm merge` re-checks approval, CI, review findings and build
  order, then merges in the repo's own style once you confirm.
- **One inbox** for every question an agent has, with afm's options and a place for your answer.
- **Steer while it runs:** hold, drop, rework or resume a ticket, or send a builder a note.
- **Pings your team** in Slack or Google Chat when a pull request or a decision waits on a person,
  and asks the right CODEOWNERS for approval.
- **A morning report** of every run, and a timeline of each ticket's steps and who did each one.

### Turns requirements into tickets
- **Takes in a requirements document** sentence by sentence, so every ticket traces to the clauses it
  carries.
- **Drafts the tickets** for you to approve; nothing reaches the tracker before you do.
- **Follows a document in git** and proposes the changes each new version needs.

### Fits your team
- **Trackers:** GitHub Issues and Linear, plus Markdown files or any tracker you can script.
- **Code host:** GitHub, through your own `gh` login.
- **Packs** hold one organisation's rules, statuses, agent plugins and stack setup, so afm itself
  stays generic.
- **Tries your stack first:** `afm stack try` proves a repo's services start under afm before it
  gets real tickets.
- **A web UI** for runs, plans, the inbox and intake, served by afm itself.
- **Several servers on one machine**, such as yours and a team's, each on its own release channel
  (latest, or one that has proven itself).
- **Your own logins:** agents run under your Claude Code login, and afm never reads or copies a
  credential.

## Quick start

You need Go 1.25, git, Node.js and npm (to build the UI), and logins for `gh` and `claude`.

**1. Install** the newest release whose CI passed:

```sh
git clone git@github.com:DesiPwr/agenticforeman.git
cd agenticforeman
go run ./cmd/afm self-update --github-repo DesiPwr/agenticforeman
export PATH="$HOME/.afm/bin:$PATH"
```

**2. Start the server** in its own terminal. It serves the API and the web UI on
http://127.0.0.1:7765:

```sh
afm serve
```

**3. Write a ticket.** With no pack, tickets are your repo's GitHub issues. Give the issue an
`## Acceptance criteria` section and the label `status: Todo`.

**4. Plan and build it**, from your clone of the repo. Issue #12 is ticket `ABC-12`:

```sh
afm plan --team ABC --github-repo acme/api --ticket ABC-12
```

Approve the plan in the UI, or with the command `afm plan` prints, and the run starts.

**5. Follow and merge.** `afm status` shows what is building, `afm inbox` the questions waiting for
you, and `afm merge` merges a ticket once it is ready:

```sh
afm status
afm inbox
afm merge ABC-12
```

## Learn more

| Read | For |
|---|---|
| [Guide](docs/guide.md) | every command, flag and setting: runs, projects, intake, the UI, servers, packs |
| [Design](docs/design.md) | how afm works inside |
| [Handoff](docs/handoff.md) | where the project stands |
| [Contributing](CONTRIBUTING.md) | how to report a bug or send a change |
| [Security](SECURITY.md) | how to report a security problem |

## Licence

Apache-2.0. Third-party licences are in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
