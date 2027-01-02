# AgenticForeman design

Nov 25, 2026 · @Naresh

AgenticForeman runs many tickets in parallel with a crew of specialist agents (architect, database, builders, QA, reviewer) that coordinate while they work, so parallel tickets do not collide on shared code, databases or ports. Every agent is a headless `claude -p` process using the operator's own Claude Code install and login, behind a runtime adapter so other AI runtimes can plug in later. A product owner only writes the requirements; one command then takes them through questions, tickets, build and review to Ready for QA. Draft 0.3, nothing built yet.

A full example of one epic, with every path the agents can take: Walkthrough

## Goals and constraints

The target is 5-6 tickets at once on one 48 GB Mac, with agents that talk mid-run and collisions blocked by code, not by prompts.

Goals:

1. Run N tickets at once with no shared mutable state between them.
2. Agents talk to each other during a run, not only through files left behind.
3. Conflicts on shared code are prevented mechanically.
4. The crew scales: more builders when work is ready, more QA when builds queue for testing.
5. Requirements are the source of truth; tickets are traced to them clause by clause.
6. Unattended: a run can go overnight and leave a morning report.
7. Roles, trackers, CI and organisation rules are plug-ins, so the core can be open-sourced.

Not in scope for now: cloud hosting, and runtime adapters other than the Claude Code CLI (the interface is there from the start; see Agent runtimes). Merging follows a configurable merge policy (see Merging and Ready for QA).

| Constraint | Consequence |
| --- | --- |
| Must drive the `claude` CLI with the operator's own login | Every agent is a `claude -p` subprocess. Other runtimes plug in later through adapters. AgenticForeman never touches credentials. |
| Go | Go, stdlib-leaning; storage is SQLite. A new dependency needs a written reason. |
| Open source | Organisation rules live in a pack, never in core. |
| One account's usage | Concurrency is capped by usage as much as by CPU. |

Vocabulary used below: a **surface** is code or schema more than one ticket may touch; a **contract** is the frozen, versioned description of a surface that consumers build against; a **lease** is a builder's temporary right to edit inside a surface; a **conflict set** is tickets that must not be built at the same time; a **ticket packet** is everything an agent is handed about one ticket.

## Architecture at a glance

&#91;embedded content: Tessera architecture · conductor, hub, agents, sandboxes\]

Two kinds of decision-maker are kept apart on purpose. The conductor is code: it owns everything that must always hold (who may run, resource caps, sandboxes, gates, the merge policy) and cannot be talked out of a rule. The architect is an agent: it owns judgment (what the shared surfaces are, what a contract says, which tickets fit together) and proposes, while the conductor enforces.

## End-to-end lifecycle

&#91;embedded content: End-to-end lifecycle · requirements to Ready for QA\]

The PO's whole job is the requirements (a PRD in GitHub or a Jira epic) and answering the questions AgenticForeman assigns. Everything between `afm start <epic>` and Ready for QA is automatic, except the approval points the pack chooses to keep (drafts and plan by default). Drafting never starts while a question on the epic is open, and the epic is not complete while any follow-up ticket is still open.

## Merging and Ready for QA

The person who started the run owns getting each pull request approved and merged; AgenticForeman tells them what is ready, routes approvals, and makes the merge one command. A pack can hand that ownership to a GitHub team instead.

1. CI reviews the pull request. If it is clean, CI approves it.
2. If CI declines, AgenticForeman hands it back to the owner with CI's findings. The owner picks another person to approve it (`afm approval request <ticket> --reviewer <user>`, or the API); AgenticForeman requests that review and watches for it.
3. Once it is approved and green, AgenticForeman tells the owner it is ready. The owner merges with `afm merge <ticket>` (or the API, later a button). At that moment AgenticForeman re-checks approval, checks, merge order and the tester check, merges with the configured method, and moves the ticket to Ready for QA.
4. The owner may also merge in GitHub directly; AgenticForeman sees the merge and moves the ticket the same way.

A typical setup this fits:

- AI reviews run in CI (for example a code review and a requirements review). When both are clean, the last one approves the pull request. It does not merge: a person presses the button on every pull request.
- Before afm, a session script did the merges: when GitHub reported the pull request approved and mergeable, it squash-merged, confirmed the merge, and moved the ticket to Ready for QA.
- When CI does not approve, the pull request needs approval from another person.

AgenticForeman's merge policy, `[merge]` in the pack:

| Setting | Example value | Meaning |
| --- | --- | --- |
| `owner` | `initiator` | The person who ran `afm start`; their GitHub login and tracker account are recorded then. `team` hands ownership to a GitHub team. |
| `team` | `dev` (used when owner is team) | A GitHub team with maintain access on every repo the pack builds |
| `notify` | pull request comment, ticket comment, API event | How the owner hears what needs them; also listed in their inbox |
| `remind_after` | proposed: 4 hours | Remind the owner if a ready pull request is not merged, and list it in the report |
| `order` | producers first | `afm merge` refuses a consumer until the producers it builds on have merged |
| `tester_check` | on | At merge time, for a repo that deploys on merge, says what a tester would see change and holds as the pack says |
| `method` | `squash` | Merge method used by `afm merge` |

After the merge, the conductor moves the ticket by target status to Ready for QA, reads the status back, and comments with the pull request and merge commit.

While a pull request waits, the ticket stays In Progress (or the pack's chosen status) and its sandbox is torn down. If the base branch moves and the pull request can no longer merge cleanly, AgenticForeman merges the base branch into it (never a rebase), re-runs review and CI, and lists it as waiting again. A ticket that starts or resumes on a branch it already had (a retry, a resume, an applied decision) gets the same merge first, before its builder takes a turn: a clean merge is committed by AgenticForeman and the builder is told what came in, conflicts go to the builder to resolve under the ticket's leases, and the merge shows on the ticket's timeline. A base that moved while a ticket built is merged the same way before the review gate runs its checks (`base_merged`), its conflicts going to the builder as a base-merge task rather than a fix round, and a check that fails and passes once a base that moved again is merged costs the ticket no fix round. Builders never merge the base themselves. The report lists every pull request waiting on approval or merge, and for how long.

## Listening to Jira and GitHub

The back and forth with people (answers, approvals, merges) reaches AgenticForeman as events: the conductor listens to Jira and GitHub through their APIs, turns what it hears into hub events, and wakes whichever ticket or agent was waiting; agents never talk to Jira or GitHub on their own behalf.

**Who talks to what:**

| Part | Talks to Jira and GitHub through | Why |
| --- | --- | --- |
| Conductor | REST APIs, through tracker and code-host adapters (for Jira, a command adapter such as a `tickets.py` script) | Deterministic code: every write is checked and read back |
| Agents | MCP connectors, read only, when a task needs it (for example reading a linked ticket or a Figma frame) | Context while working; writes go through hub tools, which the conductor carries out |
| People | Jira and GitHub as they do today, plus AgenticForeman's API and inbox | Nobody has to learn a new place to answer |

**What AgenticForeman listens for:**

| Source | Event | What it wakes |
| --- | --- | --- |
| Jira | A question ticket gets an `Answer:` comment, is reassigned, or changes status | The question gate: check, apply, close, resume the waiting ticket |
| Jira | A comment disagreeing with an answer | Reopens the question and routes it back to the answerer |
| Jira | A new child ticket on the epic | Planning |
| Jira | A person moves a story's status (for example QA sends it back) | That ticket's state; QA Failed goes back to building: the sweep of `afm serve` reads the tester's comments since afm's merge comment, moves the ticket back to ready, and the next run resumes its builder with them on a new branch from the base, opening a pull request linked to the first (the pack's `qa_failed` status; off when unnamed) |
| GitHub | A push to the requirements repo or the prototypes repo | A delta review of the changed clauses |
| GitHub | A review is submitted on a AgenticForeman pull request (CI's approval, or a teammate's) | Tells the run's owner it is ready to merge, or hands it back. A person's changes-requested review resumes the builder with the review's summary and every open review comment (file, line, text; resolved threads and those answered "skip" left out), runs the review gate, pushes to the same pull request, replies on it with what changed and asks for a re-review; after two rounds, as for CI, the ticket is held with the open comments |
| GitHub | Every check on the head completes (required or not, but for those `[ci] ignore` lists; every page of them is read, and a failed job is not hidden by a same-named pass in another workflow or event) | CI gate: pass, fix round, or `flake-check` |
| GitHub | Every counted check on the head passed, and QA left a criterion for the CI step naming a check that runs only locally: one `[ci] local_only` (or the project's `CILocalOnly`) names by command, or one only workflows that never report on the pull request's head run (no `pull_request` trigger, and no `push` without a branch or tag filter) | A check GitHub reported on the head is always read from GitHub. Otherwise never waited for on GitHub: Met by afm's newest recorded run of it on the head, from the builder's `run_check` on a clean worktree; a run on an older commit, a failed one, or none is a fix round telling the builder to run it with `run_check`. A check found only from the workflows, which no run check or `local_only` command runs, holds the ticket for a person instead, naming `[ci] local_only`: no builder could run it. The pull request body and QA cite afm's record. The plan lists criteria naming such a check |
| GitHub | No check at all on the head for `[ci] no_checks_grace` (10 minutes by default) | `ci_none` with the reason, then CI passes if `[ci] allow_no_checks` (or the project) allows a repo without CI, else the ticket is held saying the repo reports no checks |
| GitHub | Every check `[ci] reviews` names completes and one failed, while other checks still run | A fix round with the reviews' comments, without waiting out the rest of the run. A failed review that left no comment while it ran waits for the whole run, so its log is read and an infrastructure failure is rerun |
| GitHub | The pull request is merged | Moves the ticket to Ready for QA |
| GitHub | The base branch moves | Checks whether open pull requests still merge cleanly |

**Two ways to receive events, behind one interface:**

1. **Polling (default).** Works on a laptop with no public address. Jira: a query for issues in the run's scope updated since the last poll. GitHub: the pull requests, reviews and check runs of the run's branches. Default every 2 minutes, configurable. Conditional requests keep GitHub polling cheap (assumed to spare the rate limit; to be confirmed in a spike).
2. **Webhooks (when reachable).** When AgenticForeman runs somewhere with a public address, or behind a tunnel, Jira and GitHub webhooks push events instantly. Polling stays on at a slow rate as a safety net, so a missed webhook costs minutes, not a stuck ticket.

Either way, events are normalised into the hub's event stream, so the rest of AgenticForeman (and the API's `GET /events`) does not care where an event came from. Every write AgenticForeman makes to Jira or GitHub is read back before it counts as done.

## The question gate

No story is drafted while any question on the epic is open, and no story is built while a question blocks it: a question is a tracker ticket assigned to the person who can answer, and work waits until it is answered, applied and closed.

**Who raises questions:** the requirements review (gaps it could not settle by looking things up), ticket drafting, and builders mid-build (through the architect's `ask_human` tool, so the architect first tries to answer from the requirements and past decisions).

**How a question is filed** (every field below is configuration; example values shown):

1. Search the tracker for the same question first, closed ones included, and read the requirements and interface docs for the topic. Comment on an existing open question rather than duplicating it.
2. Create a Task under the epic, summary `Q: ...?`, label `question`, one question per ticket.
3. Assign it by topic: product questions to the PO, design questions to the designer, other topics to their configured owner.
4. Description in three parts: **Context** (what the code or document says now), **Options we see** (numbered, one marked recommended), and a link to where the question came from.
5. Link it as blocking the waiting story, then read the story back to confirm the link.

**What waiting means:**

- **Before drafting:** the whole epic waits. Drafting starts only when every question on the epic is closed.
- **During a build:** only the blocked story waits. Its builder is parked (session saved, containers stopped, worktree kept) and its slot goes to other ready work. Its tracker status follows the configured "blocked" rule (a status, a flag, or unchanged).

**Answer, apply, close.** The answerer updates the requirements when the answer changes a rule, comments starting `Answer:` with the document version, and reassigns the question. AgenticForeman then plays the developer's part from the team rule:

1. Reads every comment on the question and its epic made after the answer. If someone the decision touches disagrees, the question stays open and goes back to the answerer.
2. Applies the answer: edits the waiting story's criteria, or adds a row to the epic's Decisions section when no story exists yet. A changed requirement triggers a delta review (section on intake).
3. Records what it applied on the ticket's timeline and moves the question to Done. Who may close is configurable (`questions.closed_by`), because closing without applying is how answers got lost before.
4. Resumes the parked builder with the answer as its next prompt. A story already in QA when its answer lands goes back to In Progress, because its criteria changed.

The conductor polls the tracker for question changes every few minutes (configurable), so nobody has to tell AgenticForeman an answer arrived.

## Reusing a team's existing skills

A team that already has Claude Code skills and scripts for this work keeps them: each becomes a stage or a gate in AgenticForeman, loaded into agents as plugins (`--plugin-dir`), not rewritten; AgenticForeman adds what the skills deliberately leave to a person, such as writing to the tracker and moving statuses.

Intake is the exception: requirements review, ticket drafting and the clause ledger are built into afm (see Intake output contract), and a pack may swap in a team's own skills for them through `[intake]`. Nothing in afm needs an outside skill to take requirements in.

The table shows a typical set, by example:

| Skill or script | AgenticForeman stage | How AgenticForeman uses it |
| --- | --- | --- |
| `wave-planner` | Planning | Its produces/consumes analysis becomes the architect's planning prompt. Nightly wave files are replaced by the continuous scheduler. |
| `branch-review --unattended` | Review gate | Runs on every branch before its pull request and after every fix round. Must-fix findings send the ticket back to its builder. |
| `pr-review` (CI mode) | CI review | Keeps running in each repo's CI on the pull request; AgenticForeman reads its findings as one of the required checks. |
| `flake-check` | CI triage | When CI fails on a test the change did not touch, decides flaky or real before a fix round is spent. |
| `tickets.py` | Jira adapter | Stays the single Jira access point: criteria classifier and its rescue pass, question and child listings, MCP fallback. |
| `design.py` | Design adapter | Reads linked Figma frames for UI tickets. |
| Runner modules (`commit_shape.py`, `repo_gates.py`, `findings_reverify.py`, usage probe, auth detection) | Conductor | Ported as conductor code: commit and title shapes, required checks from the ruleset, re-verifying review findings, usage limits, stopping on auth failure. |

A team's agent brief (such as an `builder-brief.md`) becomes the builder role's prompt, with one change: builders still never write to the tracker themselves, but they now ask the conductor to (status moves, questions, follow-up tickets), so nothing waits for a person to file it in the morning.

## Repo rules and branch-review

Every agent works under the same rules a person on the team does, loaded from the repo and the organisation pack, and every branch must pass `branch-review` against those rules before it can become a pull request.

**Where rules come from,** in layers (later wins where they overlap):

1. The organisation pack: team rules (such as a shared `team/CLAUDE.md`) and the review standard (`review-rules.md`).
2. The repo's own `CLAUDE.md` and its skills, loaded by the CLI from the ticket's worktree.
3. The repo's settings in `afm.toml`: fast checks, required CI checks, design sources, database rules.

| Rule area | Where it lives | How it is enforced |
| --- | --- | --- |
| Code formatting | Repo linters and formatters | Fast checks before every push |
| Design and patterns | Repo `CLAUDE.md` | `branch-review` design and architecture lenses |
| UI design | Prototypes repo, handoff docs, Figma | Design adapter feeds the builder; `branch-review` compares the UI change with the linked design |
| Database rules and format | Repo `CLAUDE.md`, migrations surface | DB agent review; `branch-review` runtime query plan against the stage database |
| Performance | Repo `CLAUDE.md`, benchmarks | `branch-review` performance lens, benchmarks on hot paths |
| Security | Review standard | `branch-review` composes a security review |
| Tests | Repo `CLAUDE.md`, test commands | Integration suite in the sandbox; test-shape gate; review checks new tests exist |
| Acceptance criteria | The ticket | `branch-review` traces every criterion to code evidence or a tracking ticket |

**The review loop.** After the builder's suite passes, the conductor runs `branch-review --unattended` in the ticket's worktree. Must-fix findings go back to the same builder session; the next round re-checks the previous findings rather than starting over. After the configured number of rounds (for example 2) unresolved must-fix findings stall the ticket with the findings attached. Only a clean review opens the pull request, and it opens as a draft, so GitHub asks no reviewer or code owner while its CI runs. The sweep of `afm serve` marks it ready for review once CI has passed on its head and afm's QA and review have no open must-fix; only then are reviewers asked or the webhook told. The run's own verdict that CI passed on the head counts as passed, as GitHub's checks passing does, since GitHub's read may count a check the run ignores; a check the run does not ignore that GitHub shows failed on that head overrides the verdict. The event of marking it ready names the checks counted. A draft always records what it waits on, whether or not its branch rules require a review. A draft green for over 15 minutes that afm has not marked ready (a must-fix still open, or GitHub refusing) is logged with why, written to its timeline once per head, and shown in the inbox and needs-me as a green draft afm has not marked ready, saying why; once what held it clears, the sweep marks it ready. A push to a ready pull request (CI fix, base update, rework) makes it a draft first, until it is green again. On start, `afm serve` makes the open pull requests of running runs drafts when their CI is not green. A repo without drafts (its GitHub plan) gets them ready for review as before, with a warning in the inbox.

## Follow-up tickets and finishing an epic

A ticket discovered during the epic is filed, planned and built in the same run, and the epic is not finished until every ticket in it, including the new ones, is Ready for QA or deliberately deferred.

A run planned for an epic takes tickets filed under it after planning, whoever files them. A plan made from the epic's ready tickets, or from picked keys that are the epic's whole set and nothing outside it, records that it takes its epic, and its run lists the whole epic at each poll. A ready or blocked ticket the plan neither plans, holds nor left out at planning joins it: the run's architect places it in the plan as at planning (repo, surfaces, size, what it builds on, and the build order derived again), the approved plan is saved with it and stays approved, and it builds like any other. A blocked one is listed as waiting for its blocker in `afm status` and on the plan page, and starts once the blocker is done. One the architect cannot place is held for a person. Each is a `ticket_joined` event: "joined the run: filed under <epic> after planning". A run planned with `--ticket` keys that are not the epic's whole set adds none, and `afm status` says it takes only its named tickets. `afm run --continue <run> --ticket <KEY>` adds a ticket by hand, such as one outside the epic (a `ticket_added` event): a running run places it at its next poll, a stopped one once continued, with the event "joined the run: added by hand by <who>". An added ticket that cannot join is never dropped quietly: held by the tracker (such as no Acceptance criteria section), not in the ready state, not listed at all, a question ticket, or refused by the architect, it is listed queued in `afm status` with "added by hand by <who>, but does not join: <why>", logged once for each new reason, and held with that reason when the run ends. It joins at the poll after the reason goes. A ticket afm files from an applied `ticket_request` is added to the run the same way ("filed by afm from ticket request decision <n>"). A request's `blocked_by` names the tickets that block its new one, by key or by an earlier request's decision number, so a consumer filed from one request is linked as blocked by the producer filed from another, whichever is applied first. A request for a new ticket states its `criteria`: one that states none, in `criteria`, under an Acceptance criteria heading in its description, or as the criterion it splits off, is refused with that reason before it is offered as a decision, and the ticket afm files carries them under one "Acceptance criteria" heading, so it passes afm's own join check with no person editing it.

A ticket that joins never holds back a pull request already open. The plan records, on the joiner, the run's tickets whose pull request was open as it joined (`joined_after`). It goes after each of them in build order, and none of them waits on it for a contract it writes, a surface they share or a file both change: the open one keeps its place in the merge line. Where the open one uses a contract the joiner writes, the joiner merges after it, and the line says so: "waits on <ticket> (#<n> open on GitHub), which had its pull request open when it joined the run, and uses the <surface> contract it writes: it merges after it". `afm merge` refuses the joiner first in the same words, and stops waiting if that pull request closes unmerged. The joiner updates onto the new base once the open one merges, as any ticket does.

The rule holds whenever the ticket joined. Every read of a run's plan, by the merge line, its waits and `afm merge`, adds to each joiner (a `ticket_joined` event) the run's tickets whose pull request opened before it first joined, so a plan saved before this rule, when an open pull request could wait on a later joiner, reads as if it had recorded them. The saved plan is left as it is; the merge line says each such move once, as a `line_reordered` event on the run: "joined after <ticket>'s pull request opened".

Nor does a joiner wait for a producer it was built without. For example, a fix for a red main joins a run while another ticket is building whose plan claimed whole packages; the fix consumes one of them, and without this rule `afm merge` would hold it for that producer though the fix was branched from main and is green there. The order check (`afm merge`, and the inbox and Home before they call a pull request ready) skips a producer of a surface when all of these hold: the ticket joined the run (its first `ticket_joined` event) after the producer started building; the ticket's pull request is open and its CI passed on a head holding its base's tip; and its head does not hold the producer's pull request head, when the producer has one. Then nothing of the producer is in it, and its green CI says it works without it. Any read that fails keeps the wait. A ticket planned with its producer from the start, a tracker blocker, and a joiner whose CI ran on an older base or whose branch holds the producer's code still wait, as before. The skip is named, not silent: `afm merge` prints "merged without waiting for <producer> (produces <surface>): <ticket> joined the run after <producer> started building, and its CI passed on <base>'s tip without <producer>'s code", and a ready pull request in Home and the inbox carries the same words (`skipped` on its Ready to merge entry and on `afm merge`'s result).

A ticket merged outside afm counts as merged. Each sweep, every 5 minutes, records the merge of a ticket's pull request that GitHub merged and afm recorded none for (one in review, or one its run marked done in the last day, as a run's own poll records no merge): a `merge_noticed` event with the merge commit, and a ticket still in review is marked done and, unless a newer run has taken the ticket up again, moved to the tracker's done status. The merge line counts a ticket as merged once its newest run with a pull request, or that marked it done, has it done, so a newer run that only resumed or queued it does not undo the merge; and before a ticket waits on one it merges after, the line reads that one's pull request from GitHub: one GitHub merged holds nothing, so a green draft waiting only on it is marked ready and `afm merge` goes ahead. A wait names the pull request's state as read: "waits on <ticket> (#<n> open on GitHub), which writes the <surface> contract it uses: it merges after it", or "no pull request yet". `afm merge` names it in every refusal for an unmerged producer, built in its run or another ("<ticket> produces <surface> and has not merged (#<n> open on GitHub)"), and for one open when the ticket joined ("<ticket> (#<n> open on GitHub) had its pull request open when ...").

Left to itself, a builder that cannot build a criterion names a producer ticket and a consumer ticket under "Tickets to file" in its pull request, and a person files them later. AgenticForeman files them itself:

1. The builder calls `ticket_request` with both tickets: the producer for the missing capability, and the consumer owning the unbuilt criterion, linked as blocked by the producer.
2. The architect checks for duplicates and scope. A request outside the epic's requirements becomes a question for the PO instead.
3. The conductor drafts both in the configured ticket format, applies the approval rule for follow-ups (a sensible default: create automatically, label them as follow-ups, notify the PO), creates them and reads them back.
4. They enter the plan graph and are scheduled like any other ticket.

Tickets a person adds to the epic during the run are picked up the same way by the tracker watch.

**When the epic is done:**

- Every child ticket, follow-ups included, is Ready for QA, or deferred with a written reason.
- The intake ledger shows no uncarried requirement clause against the tickets as they are now.
- No question on the epic is open.
- Stalled tickets have been retried per policy; any still stalled are listed in the report with what is needed.

Only then does the conductor move the epic to its configured "done building" status (if any) and write the final report.

## Configuration model

Nothing about any one organisation is in AgenticForeman's code: the tracker, its statuses, the people, the requirement and ticket formats, the rules and the crew size all come from an organisation pack plus one file per repo.

| File | Holds |
| --- | --- |
| `pack/pack.toml` | Tracker, workflow, questions, people, requirement and ticket formats, crew, limits |
| `pack/rules/` | Team rules and the review standard (for example `team/CLAUDE.md`, `review-rules.md`) |
| `pack/plugins/` | Skills loaded into agents (for example a review toolkit and a ticket-drafting plugin) |
| `pack/roles/` | Role prompt overrides (for example the builder brief) |
| `<repo>/afm.toml` | Base branch, sandbox, fast checks, required checks, design sources, deploys-on-merge |

An example pack for a team on Jira:

```toml
[tracker]
kind = "jira"
base_url = "https://example.atlassian.net"
project = "ABC"
issue_types = { story = "Story", task = "10003" }
criteria_field = "acceptance criteria"     # found by name, such as customfield_10136
criteria_heading = "Acceptance criteria"
links = { blocks = "Blocks", relates = "Relates" }

[workflow]                                  # transitions chosen by TARGET status, never by name
on_build_start = "In Progress"
on_ready       = "Ready for QA"             # trap seen in practice: a transition NAMED "Ready for QA" can land in IN QA
ready_trigger  = "pr_merged"                # CI approves; the merge policy below merges
on_question    = "unchanged"                # or a status name, or a flag
qa_statuses    = ["In QA", "Ready for QA"]  # an answer arriving here sends the story back
epic_done      = ""                         # optional

[merge]
mode = "external"                          # a person merges: afm merge, the API, or GitHub
owner = "initiator"                        # or "team"
team = "dev"                               # used when owner = "team"; a repo file may override it
remind_after_h = 4
method = "squash"
order = "producers_first"
tester_check = true
fallback = "request_review"                # CI declined: ask a person, ticket waits

[questions]
label = "question"
prefix = "Q:"
answer_prefix = "Answer:"
applied_prefix = "Applied:"
closed_by = "afm"                       # applies, comments, then closes
owners = { product = "<PO account>", design = "<designer account>", foundation = "<owner account>" }
filter_url = "https://example.atlassian.net/issues/?filter=10001"

[requirements]
sources = ["github:<requirements repo>/<epic dir>", "jira:epic"]
clause_grammar = "numbered"                 # numbered requirements, criteria, labelled lines
design_sources = ["github:<prototypes repo>", "handoff:docs/handoff/<screen>.md", "figma"]

[approval]
drafts = "human"                            # or "auto"
follow_ups = "auto"
plan = "human"

[git]                                       # assembled by code; each left out keeps afm's shape
branch = "{type}/{KEY}-{slug}"
pr_title = "{type}({scope}): {KEY} {summary}"
commit = "{type}({scope}): {summary} ({KEY})"   # stated in each builder's brief

[ci]
reviews = ["ai-review / Claude review"]     # a failed review is fixed with its comment, never rerun
ignore = ["Vercel"]                         # checks that do not count; every other check does, required or not
local_only = ["make e2e"]                   # run only locally or by hand: run_check runs them, a criterion is met by that recorded run
no_checks_grace = "10m"                     # a head with no check at all after this is ci_none
allow_no_checks = false                     # then CI passes when true, else the ticket is held

[crew]
max_agents = 6
builder_max = 4
qa_max = 2
model = "claude-opus-5-5"

[limits]
usage_max_pct = 80
usage_week_max_pct = 95
agent_timeout_s = 5400
ci_timeout_s = 1800
review_rounds = 2
ci_fix_rounds = 2
```

A repo file, for example acme/web, whose base branch is `staging`:

```toml
[repo]
base = "staging"
deploys_on_merge = "staging"                # triggers the warn-the-tester check

[checks]
fast = ["npm run lint", "npm run typecheck", "npm run check:arch", "npm test"]
required = "from-ruleset"                   # read from GitHub branch rules

[design]
sources = ["figma", "github:<prototypes repo>"]
```

At start, AgenticForeman validates the pack against the live tracker (every status reachable, every transition target found, every owner account real) and refuses to run on a mismatch, rather than failing on ticket ten.

## API first, UI later

Every action in AgenticForeman is a call on the conductor's API, and the `afm` command line is only a client of it, so a web UI can be added later without touching the core.

- **Local HTTP API** on 127.0.0.1, JSON in and out, served by `afm serve`. A token file in the operator's config directory authorizes calls. Sign-in for several users comes with the UI.
- **Event stream** (server-sent events) of everything that happens: ticket state changes, questions filed and answered, approvals needed, merges ready. A UI, a chat bot or a script can follow a run without polling.
- **An inbox per person:** what needs them right now, such as approvals to request, pull requests ready to merge, and questions they own.

First version of the API:

| Call | Does | Command line |
| --- | --- | --- |
| `POST /runs` | Start a run for an epic; records who started it | `afm start <epic>` |
| `GET /runs/{id}`, `POST /runs/{id}/stop` | Run status, with the plan usage limits it enforces (`usage_max`, `weekly_cap`) once it starts; stop cleanly | `afm status`, `afm stop` |
| `POST /runs/{id}/continue` | Continue a stopped run where it was, with the options it started with (kept for every run): its open pull requests go on waiting, tickets that were building are put back in the ready status and resume in their builder sessions on their own branch, tickets waiting on CI, merges or blockers go on waiting, tickets held or stalled for a person stay held or stalled with their reason, kept work and open pull request (so `afm resume` and `afm rework` work on them as before), and nothing is rebuilt from scratch. A planned ticket afm moved to the in-progress status but is not building is held as stuck, with that reason, rather than listed as waiting for the tracker forever, so it can be resumed; one a build launched in this start moved there and that ended without a builder is instead moved back to the ready status and queued again, or held with the failed move as its reason. An architect's retry of a ticket a person resumed while it waited for a builder takes the ticket off the builder queue as it starts, so it is never dropped from the queue and held as stuck. A ticket waiting its turn in the queue (for a builder, its own running builder or capacity) is never held as stuck, whatever its tracker status: found in progress waiting for a builder or capacity, so with nothing building it, it is moved back to the ready status and keeps its place, so it builds once the room frees; one waiting for its own running builder is left in progress. Each continue also repairs a ticket an older afm's continue listed queued although it was held: queued waiting for the tracker, in progress there, a stall its last event; it is held again with the pull request its stall named. On start, `afm serve` continues every run it stopped as it ended (as for an upgrade: `afm self-update`, then a restart) and every run a crash left running; a run a person stopped stays stopped. A run ends as finished only when every ticket it planned or recorded is done or closed unmerged; one that runs out of work with tickets queued, held or stalled ends as stopped, its end saying how many and which, so it can be continued. A run an older afm marked finished with tickets not done is continued too. The run board and `afm status` say why a run ended and, when it can be, how to continue it. A run already running, finished with every ticket done, or started by an older afm that kept no options answers 409. A new run of a ticket whose pull request an earlier run left open takes it up: built again on its branch, the base merged in first, when the tracker lists it as ready, else waited on; it never opens a second one | `afm run --continue <run>`, the run board's Continue |
| `POST /runs/{id}/tickets` | Add tickets to a run by hand, such as ones outside its epic (`{"tickets": [...]}`), each recorded once as a `ticket_added` event: a running run places each in its plan at its next poll and builds it, a stopped one once continued. A run whose plan is not approved yet answers 409. `"first": true` also marks each first | `afm run --continue <run> --ticket <KEY>`, `afm run --continue <run> --first <KEY>` |
| `POST /runs/{id}/first` | Mark tickets already in a run first (`{"tickets": [...]}`), or with `"clear": true` take the mark off, each a `ticket_first` or `ticket_first_cleared` event; answers the run and every ticket marked first after it. A ticket not in the run (recorded, planned or added by hand) answers 404; a run planned and not started, or ended and not continuable, 409 | `afm first --run <run> <KEY>... [--clear]` |
| `GET /tickets`, `GET /tickets/{key}` | Tickets with state, owner agent, sandbox, pull request. A ticket in the run's plan that no run has started building is state `planned`, with the plan's view of it in `planned`: summary, criteria read from the tracker and their source (or why none are shown), repository, role, size, the surfaces it produces and consumes, what it waits for, its place in the build order and its tracker link. A key in neither the plan nor the run's tickets is 404, naming the run | `afm status --tickets` |
| `GET /questions` | Questions and their state | `afm questions` |
| `GET /inbox` | What needs the caller: open decisions first, each with its question and options | `afm inbox --run <id>` |
| `GET /feed` | The operator feed (`docs/contracts/operator-feed.md`): every item needing the operator from this server and every other named server, each with its server, kind, ticket, epic, title, why, how many tickets it unblocks, since when, details and options, ordered by what unblocks most then oldest; what is merging and why it waits; what afm resolved itself. `?local=1` is this server's part | `afm inbox`, the UI's Needs you; `afm inbox --wait [--since <mark>]` reads it until it changes, for a session watching afm in the background (`docs/operator-session.md`) |
| `POST /feed/act`, `POST /feed/undo` | Take an item's option on the server that holds it, the same call the CLI makes; an undoable one waits out a short window (`undo_seconds`) in which `undo` puts the item back, and one that cannot be undone says so on the option | the UI's Needs you |
| `GET /switches`, `PUT /switches/{name}` | The switches for what afm does without asking, each with its one line on what it means, on or off and who set it: automatic merging and reaching the operator when away, which the operator's Claude session acts on, and re-running a failed check once and asking reviewers again, which afm does. No switch approves or starts a plan | the UI's Setup |
| `GET /switches/servers` | Every server's switches, this server's first (`server` empty), a server that cannot be read with why | `afm inbox`, which prints automatic merging and reaching the operator when away per server after the feed, for the operator's Claude session (`docs/operator-session.md`) |
| `GET /connections`, `POST /repos/inspect`, `GET /capacity` | The Setup screen: each connection's live status and what to do when it is down (`?fresh=1` checks now); a repository read from its address, cloned once under afm's clones folder, with its base, checks and test setup for the operator to confirm; the machine's room, each project's builder limits and every server's version and state | the UI's Setup |
| `GET /work` | The Work screen (`docs/contracts/work.md`): every named server's gauges, runs, tickets with stage, wait, why and time per step, agents now, one activity feed newest first, and epic cards. `?local=1` is this server's part | the UI's Work |
| `GET`, `POST`, `PUT`, `DELETE /servers/{name}/{path...}` | The named server's own call `/{path}`, made with its token, so a page signed in here reads and acts on another server's ticket, its event stream included; this server's own name is its own call; only API calls are sent on, never the sign-in routes or the page (`404`) | the UI's ticket side panel, Work's Stop run |
| `POST /inbox/{id}/dismiss` | Take a held or stalled ticket's item out of the inbox, by its `id` (`<run>:<ticket>`), with a `reason` (required) and `by`. The ticket stays as it is; its timeline says who dismissed it and why. An item already gone, or of a ticket not held or stalled, is refused with 409 | `afm inbox dismiss <id> "<reason>"`, the inbox's Dismiss button |
| `GET /decisions/open` | Every run's decisions waiting for a person: question, tickets it affects and holds, options, the recommended one and why, its question ticket | `afm inbox` |
| `POST /decisions/{id}/answer` | Answer a decision (`option` by number or text, `note`, `by`); records who answered and when, tells the asker, and frees the tickets held for it (in a run with an architect, once the answer is applied; see Applying a person's answer). A decision already answered, here or in the tracker, is refused with 409. The answer's `applies` says which run applies it: the run that raised it, or, once that ended, how to continue it | `afm decide <id> <option> [note]` |
| `POST /decisions/{id}/ask` | Ask one open decision in the pack's tracker on a person's request: files its question ticket as `questions = "tracker"` does and links it, so an answer there settles it; one already linked files none and names its ticket | `afm decide ask <id>` |
| `POST /decisions/{id}/applied` | Mark an answered decision applied, for an answer a person already carried out by hand (`note`, `by`); records who and when as `applied_by`, `applied_note` and `applied_at`, and afm never applies it. One still open, or applied already, is refused with 409 | `afm decide applied <id> [note]` |
| `POST /tickets/{key}/approval-request` | Ask a named person to approve a pull request CI handed back | `afm approval request <ticket> --reviewer <user>` |
| `GET /tickets/{key}/merge` | Whether the ticket's pull request is ready to merge (approved, green on a head that holds its base's current tip, its base not red unless its CI passed on the red tip itself, no must-fix finding, GitHub mergeable), what it waits on if not and what afm is doing about it | `afm merge <ticket>`, before its confirm |
| `POST /tickets/{key}/merge` | Re-check and merge with the repo's own method (or `method`), a squash taking the conventions' commit subject, then move the ticket to Ready for QA. After the merge afm asks GitHub to merge the new base into every other open afm pull request of that repo, which then waits for its CI on the new base. One whose CI ran on an older base is refused with 409, and afm asks GitHub to bring it up to date | `afm merge <ticket>` |
| `GET /home` | Every epic the server knows (followed by intake, or known from runs planned for it), newest activity first: stage, PRD, tickets built of total, what needs a person (questions, drafts and changes to approve, plans to approve, pull requests ready to merge, held tickets with why, tickets QA sent back), the weekly plan usage its runs used, and the week's usage now. `GET /epics/{epic}` carries the same `needs_me`. Each epic also carries its `activity`: a Now line (who acts, afm and which agent or the person, what in plain words, since when, and a link on the person's turn), a Next line (what follows and whether it needs the person), the latest steps across the tickets of its run building (ticket, agent, what it did, newest first), and the error afm hit for it (a failed PRD read with when afm reads it again, a failed plan, a stalled ticket) with what afm does next. `GET /epics/{epic}` carries the same `activity`, and `afm status --epic <key>` prints it | Home page |
| `GET /home/events` | Server-sent events: one `home_changed` each time what Home and the epics' pages show may have changed (a run, ticket, intake, draft, question, plan or followed document moved, or a plan began or ended), from a cheap fingerprint of the store read every poll. The UI reads `GET /home` or `GET /epics/{epic}` again on each, so Now and Next move without a reload | Home page, epic page |
| `GET /epics/{epic}/merges` | Ready to merge: every open afm pull request of the epic's tickets across its repos, in build order, with CI, QA and review verdicts, should-fix findings, GitHub's mergeable state, and what each waits on (CI on the new base after another merge, and why); `stopped` lists the repos whose base branch is red, naming the afm merge that turned it red, into which afm merges nothing until it is green but a pull request marked `fixes_red`, whose CI passed on a head holding the red tip: it cannot make the base worse and may fix it, so it is listed and merged first (the inbox says the same as a `base_red` item); `repairs` says, for each red base an afm merge turned red, "<repo>: <base> is red since <merge>, fix: <ticket>" (or where deciding on the fix stands) until it is green: afm diagnosed it with the architect from the failing logs, the merged ticket's criteria and the epic's requirements, and put the drafted fix ticket to a person as a decision whose yes creates it and builds it ahead of the repo's other tickets. The decision quotes the failing tests and their messages from the logs, not the logs' last lines. A failure that is only tests timing out, or whose failing tests pass when afm runs them on the red tip with the run's one-test command, looks flaky: the decision then offers to re-run the failed job once (recommended) beside a fix ticket drafted for the slow test, and a green re-run makes the base green. A fix a person took over (its ticket dropped, closed, parked by a decision such as "fix it by hand", or held with `afm hold`, followed into any run a resume moved it to) no longer holds the repo's other tickets, and its line says "<ticket>, taken over: a person is fixing it by hand"; `afm repair release` does the same by hand, and its line names who released it and why. The repair stays open, and merges into the red base stay stopped, until it is green | epic page |
| `POST /repairs/release` | Release a repo's wait for the fix of its red base (`repo`, `reason`, `by`), for a fix no afm ticket can make: its tickets start and its pull requests are posted for approval while the base stays red, recorded as a `base_repair_released` event naming who and why. A repo with no repair under way answers 404, and one with no ticket waiting for a fix 409 | `afm repair release <owner/name> "<reason>"` |
| `POST /epics/{epic}/merges/{key}` | Merge one ready pull request of the epic as the person; refused with 400 unless `confirm` is set, and 409 when it is not ready | epic page's Merge button |
| `POST /epics/{epic}/merges` | Merge the confirmed `tickets`, one at a time in build order, each re-checked first; stops at the first failure and says why (`failed`, `reason`, `left`). Refused with 400 unless `confirm` is set | `afm merge --epic <key> --ready`, epic page's Merge all ready |
| `POST /tickets/{key}/resume` | Put a held or stalled ticket back in the tracker's ready status with a note (`note`, `by`). A ticket in review whose pull request is a draft afm has not moved for over an hour is taken too, as nothing else will move it: it is built again on its branch toward that pull request, the worktree recreated from the branch if it was removed, a run still waiting on it stops waiting, and `next` says what afm does with it. The next run resumes its builder session in the kept worktree with the note and the hold reason as its first prompt, or starts a new builder from the recovery ref with both in its brief. A ticket held in a run still running, including one `afm serve` continued after a restart, is started by that run at its next read of the tracker, on its branch and toward its open pull request, and shows "resumed: starts when the run next reads the tracker" until then. Once its build opens or updates its pull request and it reaches review, it leaves every other run of its repo that had it only resumed (each says so on its timeline), so it takes its place in the merge line like any other ticket and status, Home and the merge line agree; a resumed row with no pull request never hides an older run's open pull request from Home or Ready to merge, and a draft the merge line holds back because it counts the ticket in another run names that run. A planned ticket shows "waits to be ready in the tracker" only when the tracker's last read did not list it as ready; when the read failed it says so, with the error. A ticket that still waits for another ticket or a person (`waits_for` on `GET /tickets/{key}`) is refused with 409 unless `confirm` is set. One an open decision holds waits for that decision; confirmed, the resume answers the decision as applied with its recommended option and a note naming the resume and the person's note, so it leaves the inbox and no run applies it, and `answered` says which decision it answered. A ticket whose run has ended is built again at once: afm records a new run of that ticket alone on the approved plan (same repo, surfaces, naming, builder patterns and run options), approved for the person's resume, and starts it (`rerun`). The ended run then shows the ticket as moved, naming the new run (state `moved`, `moved_to`; "moved to run <n>" in `afm status`, the run board linking it there), not resumed, held or building there; its end no longer counts it as not done, and its page there says the new run's state (`moved_state`) and links its page in that run. A continue of the ended run leaves it alone. With `replan`, a ticket held in a run still running stays held there ("resumed for a new plan"), as that run builds only on its own plan; approving a new plan with it, or starting that plan's run, moves it out of every other run that holds it without building it, each marked moved to the new run, so only the new run builds it, with its own plan's leases. A plan whose ticket has a builder at work in another running run is refused with 409, naming that run, and `afm hold` and `afm drop` with no `--run` act on the running run where the ticket is live, not merely the newest. It waits for the next plan instead (`replan` says why) when `replan` is set, the ticket's criteria changed since the plan was approved, or afm kept no run options for the run. `checks` and `builder_allow` replace the plan's for the rerun; builder patterns other than the plan's widen what builders may run, so they are refused with 409, naming the change, unless `confirm_patterns` is set. A resume, and a new plan of the ticket, supersede its held entries in other runs: they leave the inbox, marked superseded on their timelines | `afm resume <ticket> "<note>" [--confirm] [--replan] [--check <cmd>]... [--builder-allow <pattern>]... [--yes]` |
| `POST /tickets/{key}/rework` | Send a ticket's open pull request back to its builder with a `note` (required) and `by`. GitHub does not let a person request changes on their own pull request, and afm opens them as the operator, so this is how the operator asks. A ticket held or stalled after its pull request opened is sent back the same way; one whose record lost the pull request (an older afm's hold could drop it) is matched to the pull request its run's events last named, when GitHub still has it open. The run that has it open takes it at its next poll as one more round of the requested-changes flow, sharing its rounds and its hold: afm comments the note on the pull request, resumes the builder session on the same branch, runs checks, QA and review again, pushes to the same pull request and comments what changed. A stopped run is continued first (as `POST /runs/{id}/continue`), then takes it. A merged, closed or not-open pull request, or a run that cannot be continued, is refused with 409 and nothing is sent | `afm rework <ticket> "<note>" [--run <id>]`, ticket page and Ready to merge's Send back to builder |
| `POST /agents/{name}/messages` | Message an agent as the operator. A message to an agent with no turn running or to come in the run (a ticket's builder once the ticket is held, stalled, in review or done; QA and the reviewer, which have no inbox) is refused with 409 and the reason, unless `queue` is set. `GET /tickets/{key}` says who a message reaches in `message` (`to`, the role `working` now, or the `reason` nobody is) | `afm say [--queue] <agent> "<text>"` |
| `POST /messages/{id}/reply` | Answer a message an agent sent the operator: the text goes to its sender as `POST /agents/{name}/messages` sends it, and the message leaves the inbox. A question answered so, or by a message to the builder that asked it (which answers that builder's oldest unread question in the run), is recorded as an `operator_answered` event that the ticket's timeline shows with the answer | `afm reply <message id> "<text>"` |
| `GET /events` | Live event stream | `afm watch` |
| `GET /tickets/{key}/timeline` | A ticket's steps in a run, oldest first: when, who did it (`actor`: an agent by `role`, afm, or a person by `name`) and a `title` | `afm timeline <ticket> [--follow]` |
| `GET /runs/{id}/report` | The morning report: what needs a person, each ticket's line, the run's totals and plan usage | `afm report` (`--markdown` for a page to paste) |
| `GET /reports/week` | The week's report: every run that ended in the last seven days, the held and stalled tickets still open first, then merged, held and stalled counts, median time to pull request, CI fix rounds, cost and plan usage | `afm report --week` (`--markdown` for a page to paste) |

When the UI comes, its first screens map onto these calls: a run board, the inbox, and the question tracker.

**Built for a UI from the start.** A UI will manage projects and show status, agents' output and logs, so every feature exposes its state through the API (a field on an endpoint, an event on `GET /events`) and needs no core change to be shown. Added for it:

| Call | Does |
| --- | --- |
| `GET /projects`, `POST /projects`, `GET /projects/{name}` | Named projects: repos, pack, base branch, checks and run options; runs and plans can name a project instead |
| `PUT /projects/{name}` | Change a project's repo, GitHub repo, pack, base branch or checks, naming who changes them; recorded in its history like a settings change, refused with 409 on a stale read. Runs already building keep what they started with |
| `GET`, `PUT /projects/{name}/settings` | Pool sizes, `max_agents`, `max_sandbox`, timeouts, review rounds, poll interval, usage limits (`usage_max`, `weekly_cap`, 0 for the default), capacity (`load_cap`, `memory_floor_mb`, `cpu_idle_floor`); a change applies from the next scaler tick, with no restart, and is recorded with who made it. A change made against a stale read of the project answers 409, so two at once never lose either |
| `GET /projects/{name}/history` | Every kept settings or project change of a project, run or no run: who changed which settings from what to what, and when |
| `GET /projects/{name}/ready?epic=` | A project's tickets in the ready status (of `epic`, or the project's own tracker project), split into `ready`, `blocked` (with `blocked_by`) and `held` (with `reason`), for the New run form to pick from. `POST /plans` and `POST /runs` take the picked keys as `Tickets`, and with them need no `Project`: afm takes the tracker project the tickets share (their parent epic, or their Linear project), or plans without one when they share none, and the run and its plan show the one it found; `POST /runs` refuses (400) a key an intake drafted for a repo the run's project does not have |
| `GET /tickets/{key}/agents`, `GET /agents/{session}/output` | A ticket's agent sessions (role, turns, usage) and what each one said and did |
| `GET /tickets/{key}/timeline` | The ticket's steps from planning to merge, oldest first, each with `at`, `kind`, `title` and `detail`, built from the run's events as the ticket page builds them (see `docs/contracts/api-backend.md`) |
| `GET /tickets/{key}/tracker` | The ticket as its tracker has it now: title, link, status and the steps under its "After merge" heading. A tracker that cannot be read is a `reason` in the answer, with the plan's title |
| `GET /runs` | Every run, newest first, with its base branch, how many tickets it has and how many merged; a run's report adds each ticket's planned title, when the plan was approved and when its last ticket merged |
| `GET /runs/{id}/log` | The server's log lines for a run, paged by `after` and `limit`; `level` keeps that level and louder (DEBUG, INFO, WARN, ERROR) and `ticket` keeps one ticket's lines, filtered before paging so a page stays full |
| `GET /runs/{id}/plan` | A run's plan for the plan page: tickets in build order with the surfaces each produces and consumes, conflict sets, held tickets, the surface map and the architect's decisions, and whether it is waiting, approved, rejected, superseded (a later plan for its epic was made, or it waited more than 7 days) or closed, with why it is superseded and a `timeline` of who approved or rejected it and when afm noticed it was superseded. A superseded plan is never built: `afm plan --approve` and `afm run` refuse it, and `afm run --auto-approve-plan` makes a new plan instead |
| `GET /runs/{id}/decisions` | Every architect decision in a run, newest first, for the Decisions page: its `kind` (lease, contract, change, stall, schema, plan, other), the request, the decision, its reason and the tickets it affects. The page filters them by kind and ticket |
| `POST /runs/{id}/plan/approve`, `POST /runs/{id}/plan/reject` | Approve a waiting plan, as `afm plan --approve` does, or reject it with an optional reason, which stops its run so it is never built. A plan that waits no more answers 409. The browser's calls are recorded as by the person whose `afm ui` signed it in (`$USER`), or `afm ui` for a sign-in that named nobody |
| `GET /inbox` items | Each item has a `kind` (plan, merge, held, stalled, question, message) and the `run_id`, `ticket` and `pr` its page is found by; held and stalled tickets add their `reason`, recovery `ref` and `kept` worktree, and the `id` they are dismissed by; one superseded or dismissed is left out. Plans waiting for approval are listed from every run. Every 5 minutes `afm serve` looks on GitHub for a merged pull request of each held or stalled ticket (its own, one on its branch, or one naming the ticket); one that merged, whoever merged it, marks the ticket done, moves it to the tracker's done status and records a `merge_noticed` event in its timeline |
| `GET /resources`, `GET /runs/{id}/resources` | CPU and memory now, by agent and ticket stack, heaviest first, and plan usage under `plan`: current and weekly figures, and each window (model, fraction used, reset time; `used` is null with no figure). `weekly` is the server's own `claude -p /usage` read, taken at most every ten minutes while asked, run or no run, with `at` (when it was read), `resets_at`, `reading` (no current figure: none yet, or its week has reset) and `failed` (why the latest read failed; the figure is then the last good one). A run with no sample, or a server with no run, answers with `plan` alone and no `at`; peaks and averages per ticket for a run |

Also wanted on the UI: cost per ticket (already recorded), a live view of an agent with a way to message it, pausing a run, ticket or agent, and the architect's decisions with their reasons. Sign-in comes before the API listens anywhere but 127.0.0.1.

## Lessons from 528 wave runs

Across 278 wave summaries (528 ticket runs), 222 ended ready and 234 stalled, and over half the stalls were about reading or waiting on CI rather than the code; median build time was 46 minutes (middle half 25 to 72, slowest tenth over 104).

| What went wrong | Runs | What AgenticForeman does |
| --- | --- | --- |
| CI status unreadable, unfinished, or still failing after fix rounds | about 128 stalls | A CI adapter that reads check runs from the API with retries, waits per check rather than per run, and uses `flake-check` before spending a fix round |
| Agent crashed or ran out of resumes, branch already pushed | 31 | Recovery from the pushed branch is automatic: resume or open the pull request from it |
| Review left must-fix findings | 29 | Same review loop, with findings re-checked each round and attached when a ticket stalls |
| Local tests or staging checks failed for environment reasons | 26 | Sandbox per ticket, validated before the first build |
| Database reset failed | 23 | No shared database to reset |
| Fix committed but push failed | 14 | Push handled by the conductor, never a force push |
| Product decision or missing producer ticket | about 9 | Question gate and `ticket_request` |

Work the operator did by hand that AgenticForeman takes over:

- Writing each night's wave file, carrying stalls forward and adding newly unblocked tickets (40 of 449 tickets were built more than once by hand re-queueing).
- Moving Jira statuses and posting merge comments (12 one-off scripts call the transitions endpoint).
- Fetching question answers, applying them and writing Decisions rows.
- Filing "Tickets to file" follow-ups and building their own wave files.
- Getting each repo's base branch right (6 runs on 25 Nov targeted the wrong one).
- Starting runners seconds apart to avoid a shared run directory, and starting databases by hand.
- Checking whether a tester is mid-test before a merge lands on staging.

Source: the wave summaries under `~/.wave-runs/` and the session scripts beside them, read 25 Nov 2026.

## Intake: requirements and tickets

Work enters three ways, and all three end with tickets in the tracker, each traced to the requirement clauses it carries and each with acceptance criteria a machine can find.

**From requirements** (`afm intake docs/prd-billing-v1.3.md --epic BILL-1`):

1. **Index.** The document is split into clauses and stored by document, version and clause id. Markdown, DOCX, PDF and Confluence come in through adapters. A footnote is no clause: a paragraph labelled `Source` or `Serves story`, or a line holding only a test reference such as `(tests 2.1, 2.2)` in backticks. A delta ignores the footnotes a version taken in earlier kept as clauses, and takes tickets off them.
2. **Review.** A requirements-review agent checks it against the target repos and database before tickets exist. It answers what a lookup can answer and routes the rest to a named owner as questions, each with options and a recommendation. Each question becomes a decision for a person with no run: it is in the decisions inbox beside the runs' own, and with `[intake] questions = "tracker"` it is also filed through the tracker's FileQuestion, blocking the epic, where an answer is read back by the sweep. Review runs once per intake.
3. **Draft.** A drafting agent writes tickets shaped for parallel work: shared surfaces pulled out as foundation tickets, everything else a clean consumer, frontend and backend split. Drafting does not start while any review question is open (`afm intake status <id>` says which and who owns them). An answer is recorded against the clauses its question names, and drafting reads each clause with those answers, which win where they disagree with its text.

Review and draft run on afm's built-in prompts (`internal/intake/prompts/`), through the runtime adapter, with nothing but afm and the Claude Code CLI. `afm intake draft <id> --repo <dir>` runs both; the intake records the repo, so later runs need no `--repo` unless changing it, and a delta or a version taken in by following starts with its previous version's or the follow's. A pack may swap in a team's skill for either, independently:

```toml
[intake]
review = "<skill installed in the operator's Claude Code>"
draft  = "<skill installed in the operator's Claude Code>"
questions = "tracker"   # or "afm", the default: where review's questions go besides the inbox
```

A swapped-in skill runs through the same adapter, in the operator's own Claude Code, invoked by name, and is given the same contract. `afm pack check` fails, naming the skill, when a named one is not installed (in the operator's Claude Code config or the pack's plugins).
4. **Ledger.** Every clause is marked carried, nothing to build, or deferred with a reason. Intake fails while any clause is uncarried.
5. **Approval.** Drafts are approved as the approval setting says (a person by default). Nothing reaches the tracker before that.
6. **Create and read back.** Tickets are created through the tracker adapter, then read back to confirm their criteria are findable.

**From existing tickets:** `afm add BILL-12 BILL-13` or `afm add --query '<tracker query>'`. Each ticket's criteria are located and classified as found, recovered (a person confirms) or missing. Missing makes the ticket **held**: never built on guesses.

**Watching the tracker:** `afm watch --query 'labels = afm'` polls for new tickets and adds them between runs, or during a run when a slot is free.

**When a requirement changes:** `afm intake <new version> --delta-from v1.3` reprocesses only changed clauses and changes nothing in the tracker. It reports each with its old and new words, the tickets the ledger says carry it, and whether it needs a new ticket; a person decides. A finished ticket is never reopened or edited: new work goes on a new ticket under the epic, for the epic's assignee. Before any ticket builds, the conductor checks its requirement versions are still the latest.

**Following a document:** `afm intake follow <path> --epic <key> --repo <dir>` registers a document kept in a git repository. While the server runs it fetches each followed document's repository every 30 minutes (set per server), with the operator's own git credentials, reading the file at the upstream branch and never writing to the repository or the working copy. A version line that differs from the latest taken in is taken in as a delta of that version, its changed and added clauses reviewed as `afm intake draft` would, and the inbox gets one item for it. The same version takes nothing in; a failed fetch takes nothing in and shows on `afm intake following`; text changed under an unchanged version line is reported as changed without a new version and not taken in.

**Questions for people:** when a decision belongs to a person, the agent files it through the tracker (Jira: a `Q:` ticket linked as blocking) and the waiting ticket is held. The answer is applied to the ticket's criteria and it re-enters planning.

Whatever the source, the conductor keeps one normalized record per ticket:

```toml
key = "BILL-13"
summary = "Show invoice totals on the account page"
repo = "web"
criteria = ["Totals show net, tax and gross"]
criteria_source = "description"     # field | description | recovered
requirements = ["prd-billing@v1.3#4.2.1"]
depends_on = ["BILL-12"]
produces = []                       # filled in by planning
consumes = ["billing.invoice-api"]  # filled in by planning
size = "M"                          # S | M | L, from the architect
state = "planned"
```

### Intake output contract

Built-in prompts and swapped-in skills write the same files into the intake directory afm gives them (`~/.afm/intake/<id>/`, beside the store). afm reads only these files, never a skill's own, and checks each against the contract below. Output that breaks it is refused with the file and the field it lacks, such as `drafts.json: tickets[1]: no "repo"`, and nothing is kept. Before each run afm removes the output files, so a stage that writes nothing fails rather than an old file being read. The same text is given to every stage (`internal/intake/prompts/contract.md`); the checks are `intake.ReadQuestions` and `intake.ReadDraft`.

**Inputs afm writes:** `document.md`, the document as taken in, and `clauses.json`, a list of `{"id", "requirement", "sentence", "label", "text", "answers"}`. Every clause a stage names must be one of these ids. `answers`, only when drafting, are the people's answers to review's questions about the clause. Drafting keeps review's `questions.json`; review clears every output.

| File | Written by | Field | Required |
| --- | --- | --- | --- |
| `questions.json` | review | `answered` | yes, may be empty: questions a lookup settled |
| | | `answered[].question`, `.answer`, `.source` | each; `source` is where it was found |
| | | `questions` | yes, may be empty: questions for a person |
| | | `questions[].id`, `.question`, `.owner` | each |
| | | `questions[].options` | at least two |
| | | `questions[].recommended` | the number of an option, from 1 |
| | | `questions[].reason` | optional; why the recommended option |
| | | `questions[].clauses` | optional; known clause ids |
| | | `questions[].tracker_key` | optional; one ticket key, of a tracker ticket already open that asks the same question. afm links the question to it and never files it again; while the server runs it reads that ticket's comments, and an `Answer:` comment naming an option settles it, whatever the ticket's status. One naming no option is shown for a person to pick. Answering in afm leaves the ticket as it is |
| `drafts.json` | draft | `tickets` | at least one |
| | | `tickets[].id` | unique |
| | | `tickets[].title`, `.repo` | each |
| | | `tickets[].kind` | `foundation` or `consumer` |
| | | `tickets[].size` | `S`, `M` or `L` |
| | | `tickets[].criteria` | at least one |
| | | `tickets[].clauses` | at least one; known clause ids |
| | | `tickets[].depends_on` | optional; ids of other tickets |
| `ledger.json` | draft | `clauses` | none twice, no unknown ones; a clause left out is kept as uncarried |
| | | `clauses[].clause`, `.status` | each; `carried`, `nothing_to_build` or `deferred` |
| | | `clauses[].tickets` | for `carried`: at least one, ids from `drafts.json` of tickets citing the clause |
| | | `clauses[].reason` | for `nothing_to_build` and `deferred` |

Drafts are kept in afm, not the tracker, with drafting's `nothing_to_build` and `deferred` marks. The ledger is worked out from them: a clause is carried by every draft citing it (and any ticket recorded against it), else as marked, else uncarried. A drafted intake does not move on while any clause is uncarried; a person carries it, or marks it nothing to build or deferred, each with a reason. A draft whose criterion says a subject stays as it is (`stays unchanged`, `remains the same`, `works as today`, a trailing `, unchanged`), where that subject shares a word with a clause it cites, is flagged on that clause, naming the criterion, the clause and what it keeps: a citation that undoes its clause. A criterion merely containing `no change` or `unchanged` about something else is not flagged.

## Planning: the plan graph

Before a ticket is built, the architect places it in the plan graph (`afm plan --epic BILL-1`), reading the ticket, its requirement clauses and the repos at their base branch.

For each ticket it records:

1. **Dependencies:** tracker links ("blocked by"), plus the other planned tickets it **builds on**: it needs their code (a store, migration, CLI or package they add), not only a contract they share. Both mean the same: the ticket starts only once those tickets' pull requests merge, so its branch starts from a base that has their code, and the plan shows it as "waits for ABC-12 to merge". A conflict set says "not at the same time"; this says "after the other merges". A builder that reports blocked naming a planned ticket not yet merged is put back to wait for that merge, with its worktree kept, rather than held.
2. **Surfaces:** which shared surfaces it produces (changes) or consumes (uses), from the surface map.
3. **Design coupling or file overlap:** two tickets adding routes to one router is cheap; two tickets changing one design is a conflict.
4. **Size:** S, M or L, used by the crew scaler.

From that it derives:

- **Foundation tickets:** producers of a surface. They run first, and their first deliverable is the contract, not the code.
- **Conflict sets:** tickets that must not overlap, only for a design dependency: two producers of a design surface, one each changes and relies on, are a conflict set, and the set names the exact things they change (the surface's `symbols`: functions, routes, types) and why. Sharing a file or a surface alone holds nobody apart: they build at once and merge in order, afm bringing the later one up to date and its builder resolving any conflict; one it cannot resolve holds the ticket for the operator, never merged with markers. A pack's `[plan] shared_append` names files every ticket appends to (docs, an API collection, generated API files): a surface of only such files never holds anyone, and a conflict confined to them is no design clash. Every plan shows its parallelism before approval, on `afm plan --show` and as `parallelism` on `GET /runs/{id}/plan`: its tickets, the longest chain of holds and blockers, and the expected peak of builders running under the run's builder cap. When the longest chain is long (`[plan] foundation_chain`, 3 by default) or the peak is under half the cap, and conflict sets on design surfaces cause the chain, the architect proposes a foundation ticket in the same plan: its title, its criteria (the shared pieces as fixed contracts, with the tests to write), and the line each other ticket gains saying it builds on the foundation and only adds, shown with both shapes side by side ("3 in a row, 1 builder at a time" against "foundation first, then 3 at once") as `foundation` on the plan. The operator approves with the split (`afm plan --approve --with-split`, or the plan page's Approve with the foundation): afm files the foundation in the ready status under the tickets' parent, adds the builds-on line to each other ticket, plans the foundation first and the others as consumers of its surfaces, and records the split on every ticket's timeline. Approved without it (`--without-split`), the plan stands as it was and the same tickets are never offered the split again. A chain of blockers or contracts the tickets already state gets no proposal, and the plan says why its chain stands (`chain_stands`). After each run, the run report (`pairs`, and its text) lists every pair the plan held apart and whether their changes overlapped, and every pair built together that changed a common file and whether they conflicted and how it was resolved; the next plan of the repo reads the last 20 runs' records, so a design whose holds never paid off holds nobody, and a file two free tickets clashed in becomes a held design. Producers of an additive surface are not a conflict set either: each adds its own files or entries, so they build at once, and a file two of them do edit is caught as any change's is, when the first merges and the base is merged into the other and its checks run again. A surface stays additive only while each producer adds new files or entries, and a shared test or docs folder where each ticket only adds its own files is not a surface at all. The plan page says each wait in plain words: which ticket, which surface, and whether it is a contract, a blocker or a conflict set.
- **Overlaps:** each pair of tickets on one surface is classed. Defining: one produces a non-additive surface the other uses, so the definer goes first and its contract is frozen. Additive: the surface is additive and each only adds to it or uses it as it is, so neither waits for the other or merges after it; both build from the base at once, and the one that merges second is brought up to date with the base, its builder resolving any conflict, before it merges. Two producers of a non-additive surface are not classed and stay a conflict set. `afm plan --show` and `afm status` list each overlap's class and why. A plan approved before overlaps were classed is classed when its run next starts or continues, and the classes are saved with the plan, which stays approved. Tracker blockers still hold a ticket as before.
- **Wait graph:** every wait between tickets (a surface lease or conflict set, a hold until another merges, the merge line's order, a tracker blocker) is recorded in one wait graph each poll. A wait that would close a cycle is not added: the ticket of the cycle nearest to merging (an open green pull request, then an open one, then one started, then build order) goes on, and the cycle and why go in the event log (`wait_refused`) and the inbox. afm ends a lease (released) or a hold until another merges (the held ticket builds without waiting) before it changes merge order, and a merge line wait only for a contract in a cycle of merge line waits, which the merge line settles by letting the first green go first. A tracker blocker it never ends: a cycle with no wait afm can end holds its ticket for a person, which the graph and `afm status` show. The scheduler and the simulation test use the same policy (`waitgraph.Graph.Wait`). As a run would end, a ticket the graph shows can move but that is still held for another ticket goes on, so a run never ends with every ticket held while one could go on. The graph is written to the event log (`wait_graph`) when it changes; the merge line reads it as well as each ticket's words, and `afm status` shows each waiting ticket's wait as a path to the ticket it ends on. A simulation test of random tickets, surfaces, blockers, contracts, pull request states and restarts rebuilds the graph each step as the scheduler does and checks that it has no cycle and some unfinished ticket can move.
- **Classing an overlap by hand or by the planner:** an operator classes one overlap of a run with `afm plan overlap <ticket> <ticket> --surface <s> --class additive|defining --why "<text>"` (a defining class names the first ticket the definer). afm saves it with the plan, which stays approved, with the operator as its source, and writes it as an event a running run applies at its next look: a pair classed additive leaves its conflict set, holds the surface side by side, and a ticket held only by that overlap starts. When a run continues and its plan still has pairs the rule left unclassed (a plan approved before overlaps were classed recorded every shared surface as only changed), afm asks the planner once, for the pairs with a ticket not yet started, whether each ticket only adds to the surface or defines it, and classes from the answers as the rule would; a pair it cannot decide stays held. `afm status` shows who classed each pair and why.
- **Readiness:** a ticket is ready when its dependencies are done and every surface it consumes that another ticket in the plan produces has a frozen contract.
- **Reference repos:** a ticket naming a repo and ref (`owner/name at <commit>` or `owner/name@<ref>`) the pack does not list as a reference repo is held, and the operator is asked how its builder gets it: add it to the pack, or build without it. The run's own repos are never asked about: a ticket naming one by its owner/name, or as `<remote>/<branch>` at a ref its clone has (a bug ticket's "origin/staging at 9cfe996", where QA saw the bug), builds in it already. `origin/<branch>` at a commit the clone lacks is still asked about. An answer of "build without it" holds for the ticket in every later plan, in any run: a new plan of the ticket, such as after its criteria change, does not ask again about a repo and ref already answered, and asks only about one it names newly.

A person approves the plan before the run by default (`--auto-approve-plan` skips it). Replanning is automatic when a ticket is added, a requirement or contract changes, or a builder reports a ticket is bigger or more coupled than planned.

Ticket states, owned by the conductor: queued, planned, contracted, building, qa, review, pr\_open, ci, ready. Any state can fall to **stalled** (tried and failed) or **held** (an input is missing, so it was not tried).

## Brokering: how the architect hands out work

The architect decides where work goes and settles disputes; the conductor carries out those decisions within fixed rules and cannot be talked out of them.

| Decision | Made by | Enforced by |
| --- | --- | --- |
| Is this ticket ready? | Conductor, from the plan graph | Conductor |
| Which ready ticket goes to the next free builder? | Conductor: tickets an operator marked first, then the architect's priority order | Conductor |
| May these two tickets run at the same time? | Architect (conflict sets) | Conductor |
| What a contract says, and when it is frozen | Architect | Hub version and hooks |
| May builder X edit surface Y now? | Architect (lease grant) | Hooks and push check |
| A builder wants a frozen contract changed | Architect | Conductor pauses affected consumers |
| A builder is stuck on design | Architect answers or reassigns | Conductor |
| Schema and migration order | DB agent | Conductor push check |

**Tickets marked first.** An operator marks tickets of a run first with `afm first --run <run> <KEY>...` (`--clear` takes the mark off), `afm run --continue <run> --first <KEY>...` or the API's `first` field. When a builder frees, a ready ticket marked first is started before any unmarked ticket, whatever order the tickets joined the run in; among marked tickets, and among unmarked ones, the order is as before (tickets others wait on, then the plan's build order, with open pull requests and kept leases ahead). Marking only changes the order tickets are tried in: a marked ticket still waits for its blockers, frozen contracts and conflict sets, and while it waits, unmarked tickets may take the builder. A running run reads the marks at each poll. `afm status` lists the tickets marked first ("First: ..."), and the API's tickets and the Work board carry `first`.

**Assignment.** The ready queue is ordered: foundation tickets first, then tickets that unblock the most others, then smaller tickets so slots free sooner. When a builder slot frees, the conductor takes the first ready ticket not in a conflict set with anything building or with a pull request still open (it waits until that one merges or closes, and `afm status` shows it waiting on it), creates its sandbox, and starts a builder with its packet. One builder owns one ticket from start to pull request; it moves to another builder only if the first stalls.

**The contract handshake:**

1. The producer's builder writes the contract first (types, endpoints, schema, error cases) to a file in the repo and proposes it on the hub. Its brief asks for this whenever its ticket produces a surface another ticket in the plan consumes.
2. The conductor starts a fresh architect turn for the proposal. The architect checks it against the requirements and every consumer's needs, and freezes it as v1 or refuses it with a reason (`contract_freeze`, `contract_refuse`). The producer is told by message.
3. Consumers become ready. The conductor starts their builders.
4. Producer and consumers build at the same time against the same frozen v1.

A consumer of a surface no ticket in the plan produces does not wait: nobody would write its contract, so it builds against the surface as it is on the base branch. A consumer whose producers finish building with no frozen contract, and no proposal waiting, waits for their pull requests to merge (`merge_wait` on `GET /tickets/{key}`, such as "waiting for ABC-8 to merge"). Once every one has merged, the base branch shows what they changed, so the consumer builds against the surface as it is there, and its brief says so. It is held for a person, with the reason in the inbox, only when a producer stalls or its pull request closes unmerged.

**Claims during a run.** A builder that claims a surface the plan did not give it gets a fresh architect turn too, which grants or refuses the claim with a reason (`grant`). The builder is told by message. A claim the architect grants on a surface another ticket holds alone (one holder at a time) is kept waiting rather than refused: its builder is told to commit what it has and end its turn, and once the holder releases the surface or leaves building the conductor grants the lease and resumes the same session. `GET /tickets/{key}` shows the wait as `claim_wait` (the request, the surface and the holder), and the ticket's `waits`, `afm status` and the inbox (kind `lease`) say "waits for <surface>, held by <ticket>". A builder that reports blocked while a claim of its own is not yet ruled is not held for a person at once: the conductor waits for the ruling, as for a turn with no report, and a claim kept waiting pauses the ticket the same way (before this rule, a builder that reported blocked before the architect ruled was held, and nothing resumed it when the ticket it waited on merged). A granted one resumes the builder with the grant; a refused one leaves the ticket held as before. A pull request that merges or closes releases any lease it still holds, such as a base update's, so a claim waiting on it is granted at the next poll. Since the plan did not give the ticket that surface, the decision says so and names both tickets, so the next plan can put them in one conflict set. A wait that would close a cycle (the holder waits for a surface the claimant holds) is refused, and a run that stops while a claim waits refuses it and sends the ticket back to ready with its work kept. A claim refused for any other reason is refused as before. Requests go to the architect one at a time, claims first, since their builders are blocked. A turn that decides nothing is tried once more; then the conductor refuses the request, so none is left undecided. A claim on a surface the DB agent owns gets a fresh DB agent turn instead, in the same one-at-a-time queue, which grants it with the ticket's migration id or refuses it; without a DB agent it is refused at once.

**A turn that ends waiting on an answer.** A builder turn that ends with no afm-report block while the builder has a request open (a claim, a question to the architect, or a decision put to a person that holds its ticket) is not judged on the missing report. In builds, CI fix rounds, rework, commit rewrites, schema fixes and base updates alike, the conductor records an `awaits_answer` event, waits for the answers and resumes the same session with them. A request with no answer in the architect's answer time (`QuestionWait`, five minutes) or, for a decision, a person's (`PersonWait`, thirty minutes) stalls the ticket with "waiting on <request>". A turn with no report and no open request is told once to report, then stalls, as before. On start, the server resumes once each ticket of a running run stalled for a turn with no report whose open request was answered after the stall, with the answer as the note, which recovers tickets stalled this way before afm waited.

**Changing a frozen contract.** A builder sends a change request with its reason. The architect refuses with an alternative, or accepts and publishes v2. On v2, every consumer building against v1 is paused at its next tool call, gets the v1-to-v2 difference, and adapts or reports it cannot. Consumers that already opened a pull request go back to building.

**Questions and disputes.** Builders ask the architect directly. It answers from the requirements, the contracts and its past decisions, or files a question for a person and holds the ticket. Its answer is recorded so later agents see it.

**Applying a person's answer.** A run whose only tickets left are held for open decisions does not end: it keeps running, starts no agent, and shows "waiting for your decision" on the run board until each is answered or the run is stopped. A decision is applied by the run that raised it; another run running in the same repo never takes it, and a run lists and counts only its own tickets. An answer given after its run ended says so and names `afm run --continue <run>`; only a run that holds one of its tickets in its own plan applies it instead. Once a decision is answered, the tracker actions its chosen option carries are applied first, in conductor code, and read back: the new ticket filed once, the criteria moved, and each held ticket's builder told its criteria as they now read; if one fails, the decision is open again with the error in the inbox and its tickets stay held. Then the tickets held for it stay held while a fresh architect turn says how the answer changes the affected tickets' criteria (each whole new list, keeping every criterion the answer does not change) and which frozen contracts they share get a next version. The conductor carries that out: it rewrites the criteria in the tracker, keeping the rest of the description, and says so in a short comment on each ticket whose criteria changed. A comment is at most three plain sentences, posted only when the ticket's content changed or a person must act on the ticket. A pull request opening or merging posts none, and neither does a stall, hold or decision about how afm runs: it is in the inbox, the timeline and the logs. A build whose branch changes no file is not delivered: no pull request, no comment and no move to review or done; the ticket is held, and one operator item carries the builder's report and asks whether to build it again. A contract's producer still building or with its pull request open goes back to building with the decision as its instruction and proposes the next version; one already merged is not reopened, and the held consumer gets a lease on the surface to propose it itself. A ticket at work whose new criteria only drop something is not sent back. Each held ticket resumes with the decision and the note as its next instruction, in its own builder session when there is one. A held ticket the answer holds until another ticket merges, as the architect's order says or the chosen option says in words ("only after ABC-70 merges"), is not resumed: the other ticket is linked as blocking it, and it stays held with its wait recorded, "waits for ABC-70 to merge (decision <id>)", shown on Home and in `afm status`. Such an answer is never taken for a CI rerun, even when it ends "then re-run the check". `afm serve`'s sweep resumes it as `afm resume` does, from its recovery ref with the decision as its note, once the other ticket is merged in afm's store or its pull request merged on GitHub, by afm or a person; if the other ticket is closed without merging, it stays held and its wait says why. Each step is a `decision_applied` event on its ticket, shown on its timeline with who decided, and the decision is marked applied so it is applied once.

**A ticket planning holds for a person.** When the architect's reply placing, classifying or splitting a ticket cannot be used twice, at planning or as the ticket joins, the plan holds the ticket and the question is filed as a decision holding it, with two options: plan it again with the answer in the architect's brief, or leave it out of the run. Like any decision it is in the inbox, on Home and the epic's page, and in Now/Next. A running run carries out the answer: plan it again has the architect place the ticket as a join does, with the answer and note in its brief, and it is then planned or held again with a new question; an answer given while the plan waits for approval is carried out once the run starts. `afm resume --replan <ticket>` on a ticket the plan holds, or one dropped from the run, does the same with no answer, closing the open question (`replan_asked`, then `ticket_replanned`). `afm drop` of a held ticket takes it off the plan's held list and closes its question, so `afm run --continue <run> --ticket <key>` joins it again as any new ticket. A ticket added that way that does not join says why in `afm status --tickets` and the run's log, whether or not the run had it before.

**Keeping the architect reliable over a night.** The architect is not one long session, which would grow without bound. Each decision is a fresh `claude -p` turn started from its briefing plus the hub's record of past decisions, written as structured records (decision, reason, tickets affected) that are cheap to reread and easy to audit in the morning.

## Scaling the crew

Each role has a pool with a minimum and maximum, and a scaler adds agents every 30 seconds when queued work and spare capacity both allow it; idle agents cost nothing because an agent is a process only while it takes a turn.

| Role | Min | Max | Added when |
| --- | --- | --- | --- |
| Architect | 1 | 1 | Always present; woken for contract, lease and design requests |
| DB | 0 | 1 per database | A schema change or migration claim is pending |
| Builder | 1 | 4 | A ready ticket is waiting and a builder slot is free |
| QA | 0 | 2 | Builds have waited for QA longer than 5 minutes |
| Reviewer | 0 | 1 | A branch is waiting for review |

Two caps sit over the pools: `max_agents` (running `claude` processes, all roles, default 6) and `max_sandbox` (live ticket stacks, default 4).

**Capacity checks.** An agent is added only when all of these pass:

1. **Usage:** the usage probe is under 80%. Above it nothing new starts; above the weekly cap (95%) the run stops cleanly.
2. **Memory:** available memory after the new sandbox stays above the floor (`memory_floor_mb`, default 1024). Available is `MemAvailable` on Linux and free, inactive, speculative and purgeable pages on macOS, not free alone. One service stack measured about 600 MB at peak under its full suite.
3. **Docker's memory** (runs with a stack): Docker's limit, less what running containers use and the new stack's need, stays above a 512 MiB margin. On a Mac, Docker's VM is capped below the Mac's memory (7.75 GB on one Mac, where a 5.7 GB stack failed from it), so the Mac's free memory says nothing of it. The need is the recipe's `memory` or the repo's largest recently measured stack, whichever is larger.
4. **CPU:** the smoothed load average is under the cap (`load_cap`, default the number of CPUs). Compile and test bursts are short (one stack peaked at 3.6 cores, averaged 0.27). With a `cpu_idle_floor` (a percent; on macOS 25 by default when a project sets neither it nor `load_cap`, elsewhere none; 0 turns it off), CPU idle since the last check must be at or over it instead, and the load cap is not checked: on macOS the load average counts threads waiting on disk and Docker's VM threads, so on 9 Dec 2026 it read 15.79 on a 14-core Mac with the CPU 73% idle. CPU idle comes from `/proc/stat` on Linux (time waiting on disk counts as idle) and `host_statistics` on macOS (a build without cgo cannot read it, and falls back to the load cap). A hold names the load average, CPU idle and available memory together. All three are project settings a running run takes at its next scaler tick, logged once when they change. A worker's figures are held to the defaults of its own platform, which its report names, not the conductor's: the idle floor on macOS, the load cap on Linux. A report naming no platform, from an older worker, is held to the load cap.
5. **Sandboxes:** live stacks are under `max_sandbox`.

**Scaling down** is natural: a builder ends when its ticket is ready or stalled; QA and reviewer end after 10 idle minutes.

**Ramp-up order.** A run never starts every slot at once:

1. The architect alone checks the plan and drafts foundation contracts.
2. One builder takes the first foundation ticket. Its sandbox doubles as a smoke test of the project's stack recipe; if it fails, the run stops before spending more.
3. More builders start as contracts freeze, one per scaler tick, so image builds and first compiles do not all land at once.
4. QA and the reviewer start when the first build reaches them.

There is no fixed builder-to-QA ratio: QA is added when builds wait for it, so the ratio follows the work. A sensible start on one machine is 1 architect, 3 builders, 1 QA and a reviewer on demand.

**More machines.** The sandbox is the heavy part, so a worker machine runs sandboxes and the builders that use them, offering slots to the conductor. Each machine uses its own operator's login. afm works well on one machine first; worker machines add to it and change nothing for a run with none.

- **One conductor.** One always-on machine holds the store, the API and the UI, and owns every repo's leases, migration order and merge order. Architects stay with it: their turns are short and stateless, but every decision must read and write the one record, so turns are serialized there. Workers run builders, QA and sandboxes, the expensive part, and keep no record of their own that the conductor does not hold. This keeps one record instead of a distributed one.
- **Approval by link and request.** A person joins by running `afm worker join` with the conductor's link, their own Claude login and GitHub access, stating slots, hours and the repos they will build. The machine checks itself (Docker, its Claude login works, its GitHub access reaches the repos) and sends a join request with the checks' results and the public half of a key it made; the conductor keeps the key's hash and fingerprint, never a secret. The request waits for a person, who approves it, perhaps with fewer slots, repos or hours than offered, or declines it. Only an approved machine says hello and is sent work.
- **How joining is built.** The conductor proves itself with the ed25519 key of its end of the link to workers (`link/conductor.key` beside its store, readable by its owner alone), and its fingerprint is in every join link, so `afm worker connect` pins the conductor the machine joined. The link (`afm-join:` and base64 JSON) holds the conductor's addresses, a one-time code and that fingerprint. The addresses are the workers port (`--workers-addr`) at each address the link to workers has, since the API listens on loopback alone: a machine with no approved key yet joins there in plain HTTP, which serves the three join calls and nothing else, while connections that open with a TLS handshake go to the link. Without `--workers-addr` no machine could reach the conductor, so no join link is made and Make new says to restart with it. It is used once and lasts 24 hours by default (a setting, 1 to 720 hours), and Make new or `afm worker link --new` turns the old one off; a used, turned-off or expired link is refused with a message saying which. `afm worker join` first sends fresh nonces the conductor must sign, so a fake conductor with another key is refused, and times the answers for the link's round trip and loss. It then checks the Claude login and plan usage, the GitHub login and push access to each of the conductor's repos, Docker and its memory, memory, CPUs, disk, connectors and the afm version. With anything missing it says what and how to fix it, and sends no request. The request waits in Needs you (kind `machine_join`) with afm's recommendation: servers, slots and repos, each with its reason from the figures, and what was left out and why. Approving, as offered or narrowed (never wider; that is refused), issues a random key for that machine alone. Hours are empty for any time, or windows of days and a time span split by `;`, such as `Mon-Fri 09:00-18:00; Sat 10:00-14:00` (a span past midnight runs into the next day). A request whose hours do not read is refused, and approving or changing a machine's hours is refused unless every minute lies within the hours it offered. Setup lists the servers a machine may serve: those it offered, or every one of the conductor's when it offered all (`server_choices`), so it can be set to some. The request names the machine's link key (`~/.afm/link/worker.key`, as `afm worker connect` uses), and the machine is kept under its fingerprint, so the link lets it in once approved. The conductor keeps only the API key's hash, and seals the key to a separate X25519 public key the machine sent, which the machine opens with its private half and keeps in `~/.afm/worker` (mode 600). The machine then calls with `Authorization: Bearer afm-machine:<name>:<key>`, and may reach only `GET /workers/me` and its own `/workers/<name>/...` routes. Every other route, and every call before approval or after removal, is refused, and each refusal is recorded (`worker_refusals`) with who, the call and why: a bad key, a route not its own, or a server it does not serve. A machine serves the servers its setting names (none, some, or `*` for all); with none it takes no work, and a server it does not serve refuses all its calls but `GET /workers/me`. Remove clears its key hash and revokes its leases, so its next call is refused and its tickets come back. Requests, approvals, declines, changes and removals are kept in `machine_history` with who and when.
- **Workers pull.** A worker connects to the conductor and asks for work, so no worker opens a port. It keeps in touch with heartbeats and reports its figures (busy slots, load, free memory and disk, plan usage as a fraction, round trip); one that stops is marked offline.
- **Placement with reasons.** The scheduler chooses each ticket's machine through one small interface (`scheduler.Placement`) just before the ticket starts. Each choice carries its reason, such as the conductor having the only free slot, or a worker being allowed the ticket's repo and inside its hours, and the reason is on the ticket's record. With no machines it always chooses the conductor (`ConductorOnly`), so runs are as they were.
- **The same commands on a worker.** A grant carries what the run adds to, and refuses, its builder and QA: the `builder_allow` patterns, the pack's `builder_tools` and the recipe's `builder_deny`. They travel in the grant because a run's own patterns are in no pack. The worker does not trust them to have been checked: each allowed pattern must pass `toolallow.Check`, each tool the pack's own rule and each deny `toolallow.CheckDeny`, or the grant is refused before any agent runs. afm's own refused commands (`git push`, `git rebase`, `git reset`) are added by the worker itself.
- **Taking work back.** A ticket on a worker is held under a lease with its own id, and every message about the work names it. The conductor takes a lease back when the machine goes offline, is paused, drained or removed, or its hours end: the machine stops the ticket and pushes what it has, and the ticket resumes elsewhere from that branch. Anything the machine sends later under a revoked lease is refused, so two machines never build one ticket. An owner can leave at any time the same way.
- **Nothing private moves.** Only work moves between machines: tickets, briefs, the ticket's part of the plan, branches, events and results. Never a credential, a session token, a login or the account behind a plan's usage; each machine pushes with its own GitHub access and runs agents on its own Claude login.
- **Several architects.** One per run, as on one machine (see Several epics at once); two architects never decide for the same run, and runs that share code coordinate through the conductor's lease table and the cross-run channel.
- **Plans.** Lending an individual plan (Pro, Max, Ultra) to work another person's conductor sends is the weakest case under the Consumer Terms (see Anthropic terms). Workers need written confirmation from Anthropic first, or a Team plan, or company API keys; afm works with any of them.

The shared foundation came first, as fixed contracts the six parts below build on side by side:

| Piece | Where |
| --- | --- |
| Machine record: a machine's owner, key hash and fingerprint, state (asked, approved, declined, online, offline, paused, draining, removed), servers, slots, repos and hours offered and allowed, versions, addresses and route, last seen; its history, its figures over time and its ticket leases | `store.Machine`, `MachineHistory`, `MachineFigures`, `MachineLease` |
| Conductor protocol: join request, approval, hello, heartbeat, figures, work request, work grant, event report, result, lease revoked, drop; versioned JSON, refusing an unknown kind, field or version | `internal/workerproto` |
| Worker routes under `/workers`, each answering 501 with its part until built; `afm worker` join, list, approve, decline, set, remove, link and timings, each naming its part; Setup's Remote resources section | `api.WorkerRoutes`, `api.WorkerParts`, `internal/cli/worker.go`, `web/src/pages/setup/RemoteResources.tsx` |
| Placement | `scheduler.Placement`, `ConductorOnly` |
| A proxy between two addresses that delays, drops, partitions and restores the link, for Go tests | `internal/linktest` |
| A worker afm process beside the conductor in the e2e suite, with its own home and fakes | `startWorker` in `web/e2e/harness/server.mjs`, `web/e2e/workers.e2e.ts` |

**Cross-repo runs.** One run may hold several repos, such as a backend and the web app that calls it. The run's own repo is given as before; each other repo is one `--with-repo owner/name=dir[,base=b][,remote=r][,worktrees=w]` on `afm plan`, `afm run`, `afm start` or `afm project add` (`RunOptions.OtherRepos` in the API), and a kept project keeps its repos, so `--use` brings them. The run records every repo it holds (`store.RunRepos`).

- **Describing repos.** Each repo of a project has a short name (ui, backend, devops), a sentence on what it holds and its stack, beside its clone, GitHub repo, base branch and checks: `--repo-name`, `--repo-description` and `--repo-stack` for the run's own repo, and `name=`, `stack=` and `description=` (last, running to the end, so it may hold commas) in a `--with-repo` value. In the API they are `RepoName`, `RepoDescription` and `RepoStack` on the options and `Name`, `Description` and `Stack` on each other repo; `PUT /projects/{name}` changes them (`repo_name`, `repo_description`, `repo_stack`, `other_repos`), recorded in the project's history, and `GET /projects/{name}` lists them in `repos`. A repo's sandbox stack still comes from its kept project or the pack's recipe.
- **Planning.** One architect plans every repo of the run. It assigns each ticket to a repo from the ticket's criteria and what each repo holds (its name, description and stack are in the question), says why, keeps a surface map in each, and names a surface other repos may consume as `repo:name` (see Shared surfaces). Routing happens at planning, not in the builder, because a builder starts inside one repo's worktree. The plan shows each ticket's repo and why, so a person approves the routing with the plan. Each ticket routed is a `ticket_routed` event on it (on `GET /events`, body `{"repo", "why"}`), and while the plan is made each ticket in `progress.tickets` on `GET /runs/{id}/plan` carries its `repo` and `repo_why`.
- **Splitting.** When the tracker can create tickets, the architect may answer that a ticket needs changes in more than one repo. It then gives one part per repo, each with its title and criteria, and the contract between them: the surface one part produces, its repo, its text and, optionally, the producer's paths. afm files each part through the tracker in the ready status, the producer first, each description holding its `Repo:` line, its side of the contract and the contract's text, links each to the original and comments on the original. The original is held ("split into ..., which are built instead"); the parts are planned in their repos, the producer producing the contract's surface and every other part consuming `repo:name`, so they wait for it to freeze. Each split is a `ticket_split` event on the original (on `GET /events`), is listed under "Splits" in `afm plan` and in `splits` on `GET /runs/{id}/plan` (with `repo_details` naming each repo's name, description, stack and base), and a person approves it with the plan. A plan of picked tickets picks the parts too. The original stays in the tracker's ready status, so every later plan (after a rejected one, say) leaves it out as "already split into ...", read from its `ticket_split` event in any run, and plans the parts instead, with the recorded split: its contract surface, the producer producing it, the consumers waiting for it, and the split shown for approval. It is never split twice. A split the architect cannot give twice is put to a person; one the tracker cannot file holds the ticket, naming any part already filed.
- **Lanes.** Each repo other than the run's own is a lane: its own sandboxes and worktrees, review gate, base branch, push and commit checks, GitHub client for pull requests, CI and merges, and commit shape. A lane's options come from the kept project of that repo when there is one, else from the run's (its stack cleared and refilled from the pack's recipe); the `--with-repo` entry then sets its folder, and base, remote and worktrees when given. A ticket's repo with no folder from either is refused before the run starts. The scheduler sends each ticket through its repo's lane (`Config.TicketRepos`, `Deps.Lanes`) and every other ticket through the run's own pieces, so a run with one repo uses exactly the pieces it always did.
- **Contracts across repos.** A consumer in one repo of a surface produced in another waits, as any consumer does, until the producer freezes the contract, then starts without waiting for the producer to merge. The contract file is not in the consumer's worktree, so its brief carries the frozen contract's text.
- **Shipping.** Each ticket is pushed to its own repo's remote, opens its pull request there, waits for that repo's CI and is done once a person merges it there. `GET /runs/{id}`, its report and the run board name every repo the run holds and each ticket's repo.

`internal/scheduler/tworepo_integration_test.go` (`go test -tags integration`) runs a backend producer and a web consumer through a two-repo run on real git repos, each with its own bare remote, real worktrees and real pushes, with only the agents, Linear and GitHub's API faked.

## Several epics at once

Each epic runs as its own run with its own architect, agents, sandboxes and records, so runs cannot see or change each other's work; only the things that are truly shared (a repo's shared code, a database's migration order, merge order, machine capacity) are coordinated across runs.

**What each run keeps to itself:**

| Thing | How it stays separate |
| --- | --- |
| Records | Every hub record (messages, tasks, decisions, contracts) carries its run id. Hub tools only return the caller's run. |
| Agents | Each run has its own architect, builders and QA. An agent belongs to one run and one ticket. |
| Sandboxes | Named `<run>-<ticket>`: own worktree, own Compose project, own ports and database. |
| Owner | The person who started the run; approvals, merges and questions route to them. |
| Configuration | A run can use a different pack (another Jira project, other statuses, other rules). |
| Report and inbox | Per run, and each person's inbox groups items by run. |

**What is shared, and how it is coordinated:**

| Shared thing | Coordination |
| --- | --- |
| Shared code in one repo | Surface leases are held per repo, not per run. If epic B needs a surface epic A is changing, B's ticket waits for A's contract, and the two architects are put in touch through a cross-run channel on the hub. |
| Migrations in one database | One DB agent per database serves every run, so migration ids and order never clash. |
| Merge order | A consumer in epic B that builds on a producer in epic A cannot merge before A's producer does. |
| Tester check | Considers tickets in QA from every run. |
| Machine and usage | One scheduler shares the agent and sandbox caps across runs by priority, then fairly, so a big epic cannot starve a small one. |

Runs are listed and controlled through the same API (`GET /runs`, a priority setting per run), and `afm status` shows every run side by side.

**Different kinds of projects at the same time.** Agents are not general-purpose workers moved between projects. A builder is created for one ticket in one repo and starts inside that repo's worktree, so it loads that repo's `CLAUDE.md`, skills, sandbox recipe and checks. A Go service ticket and a Next.js ticket from different epics are built side by side by two builders that never share context. What does not change between project kinds is the role (builder, QA, reviewer) and the gates; what changes is the repo's rules, which come from the repo.

## Shared surfaces: preventing collisions

Collisions are blocked twice: a hook stops the edit as it happens, and a check at push time catches anything the hook missed.

The architect writes the surface map at planning time, in the repo, and it is reviewed with the plan. Each map names the epic and tickets it was proposed for and is kept per epic (per ticket set for a plan of picked tickets). A later plan reuses a kept map only when it covers every ticket being planned and is for the same epic; otherwise the architect proposes a fresh one, so one epic's surfaces never classify another's tickets. The plan says which kept map it used, or that its map was proposed for it:

```toml
# .afm/surfaces/billing.toml
epic = "Billing"
tickets = ["BILL-12", "BILL-13", "BILL-14"]

[surface."billing.invoice-api"]
paths = ["services/billing/api/**", "shared/types/invoice.go"]
contract = "docs/contracts/invoice-api.md"
symbols = ["type Invoice", "GET /invoices"]   # the exact things tickets change or rely on

[surface."billing.pages"]
paths = ["web/billing/**"]   # no design: tickets sharing it build at once

[surface."db.migrations"]
paths = ["**/migrations/**"]
owner = "db"          # leases granted by the DB agent, not the architect
```

A plan of several repos (`afm plan --with-repo owner/name=dir` or `--repo owner/name=dir`, repeated, or a kept project's repos) keeps one map in each repo, for that repo's tickets, proposed by the architect reading that repo; every turn may read the run's other repos too. Each ticket is classified against its own repo's surfaces, plus the other repos' surfaces that have a contract, which it may only consume (named `repo:name`). Each repo's CLAUDE.md files give its own branch, pull request and commit shapes, applied to its own tickets and its lane, and the DB agent gives out each repo's migration ids from that repo's own. A plan of one repo is as before.

The rules:

1. **Producers before consumers.** Consumers stay planned until the contract is frozen, when some ticket in the plan produces the surface.
2. **Leases for edits.** A check that runs before every `Edit`, `Write` and `NotebookEdit` (a `PreToolUse` hook) compares the path with the surface map. An edit inside a surface without a lease is blocked, and the reason tells the agent to claim it or ask the architect. The approved plan has already decided which ticket produces each surface, so when a ticket starts building the conductor grants it those leases itself and logs each grant as a `lease_granted` event; only other surfaces need a claim and a grant. A ticket held or stalled in an earlier run of the repo also gets back, as it starts, the leases and migration ids it held there, each granted again with a reason naming the earlier run and request, unless another ticket in the new run holds the surface alone or has the id. `GET /tickets/{key}` lists a ticket's `leases`, a carried one with its `carried_run` and `carried_request`. A ruling through `grant` may name, in its reason, only the request it decides or one granted in the run: the hub refuses any other, as an earlier run's grant is not open in this one.
3. **The push check closes the shell gap.** A shell command can still write a file, so before every push the conductor compares the files the push changes with the surface map and refuses a push touching a surface the ticket holds no lease for. A push to a branch already on the remote is checked only on the files it changes since the remote's copy, so a fix on a pull request an earlier run opened is not refused for that run's files. Before every push, a ticket's first publish included, the conductor first leases each surface the push changes files in that the ticket was never granted in the run, inside its plan or not, as a format check reformatting a file the base carries unformatted touches a surface no plan foresaw. A free one is granted, logged and shown on the ticket's timeline; one another ticket holds makes the push wait ("Publish waits: ABC-2 holds e2e"). Only the DB agent grants a DB-owned surface, so a push touching one unleased is still refused, as is any push the check refuses after that.
4. **One holder at a time** only for a design: a surface that is a contract, interface, schema, migration order or behaviour another ticket relies on, marked `design = true`, given a `contract`, or the migrations the DB agent owns. Any other surface, and surfaces marked `additive = true` (new routes in one router), allow several: tickets that only share its files build at once and merge in order, the later one brought up to date with the base. A ticket whose produced design another ticket holds waits to start rather than starting with some of its leases.
   A CI or review fix round on an open pull request is the exception: it starts with no lease, whoever holds its surfaces or builds in its conflict set, and may edit the surfaces its ticket produces. Before it pushes, the conductor leases only the produced surfaces its push changes files in, waiting then if another ticket holds one ("CI fix waits: ABC-2 holds api"). A fix that only edits the pull request's description, or files outside every surface, never waits.
5. **Leases expire** when the ticket leaves building, or after a set time with no edit.

Files outside every surface need no lease, and most of a typical ticket's work is there.

## How an agent ramps up

A new agent gets six layers of context, so it can start useful work without re-reading the whole repo.

| Layer | Source | Delivered by |
| --- | --- | --- |
| Role | `roles/<role>/prompt.md` | `--append-system-prompt` |
| Repo conventions | The repo's own `CLAUDE.md` and skills | Loaded by the CLI from the worktree |
| Organisation rules | The team's pack | `--plugin-dir` and `--settings` |
| Hub tools | AgenticForeman's MCP server | `--mcp-config --strict-mcp-config` |
| Enforcement | Hooks | `--settings` |
| The work | The ticket packet | The first prompt |

**The ticket packet** is what a builder is handed for one ticket:

1. The ticket: summary, criteria, links.
2. The requirement clauses it carries, quoted from the latest version.
3. The contracts it produces or consumes, at their frozen version.
4. Its leases, and the surfaces it must not touch.
5. Its sandbox: worktree path, service URLs and ports, database connection, test command.
6. The architect's past decisions that touch it.
7. Its definition of done.

QA gets the same packet plus the builder's branch; the reviewer gets it plus the diff.

**Briefings.** Understanding a large repo costs time and tokens, and every builder would pay again. So at the start of a run one agent per repo writes a briefing: layout, how to build and test, where the shared code is, unwritten conventions. By default it is a file added to every packet. The faster option is to clone the briefing session for each builder (`--resume <id> --fork-session`), so it starts with the briefing already in mind; that needs a test first, because sessions are stored per working directory and each builder has its own worktree.

**Between turns an agent has no process.** Its session id is kept in the hub, and the conductor resumes it (`--resume <session-id>`) when a message, task or CI result arrives.

## Coordination protocol

Agents coordinate through the hub (a SQLite database) using tools served over MCP, and messages reach a busy agent on its next step rather than at the end of its turn.

| Tool | Who may call it | Purpose |
| --- | --- | --- |
| `send(to, body, kind)` | All | Message an agent or a role; kind is info, question or blocking |
| `inbox()` | All | Read unread messages; blocking ones stay open until acknowledged |
| `ack(message, note)` | All | Say a message was acted on; the only way a blocking message closes |
| `report(status, summary)` | All | Tell the conductor how this turn ended |
| `claim(surface)` / `release(surface)` | Builders, DB | Ask for or return a lease |
| `contract_get(surface)` | All | Read a contract at its frozen version |
| `contract_propose(surface, text)` | Builders | Draft a contract or request a change |
| `contract_freeze(surface, version)` | Architect | Freeze a version |
| `contract_refuse(surface, version, reason)` | Architect | Refuse a proposed version, with what to change |
| `grant(request, yes or no, reason)` | Architect, DB | Decide a lease |
| `decide(question, answer, tickets)` | Architect | Record a decision |
| `task_create`, `task_update`, `task_list` | All | Shared task board |
| `ask_human(question, owner)` | Architect | File a free-text question for a person |
| `ask_person(question, title, tickets, hold, options, recommended, reason, kind, requirement_document, requirement_version, requirement_clause, only_product_owner, actions)` | Architect, DB | Put a decision to a person with 2 to 4 options and a recommendation; tickets in `hold` wait for the answer. `actions` are the tracker changes an option makes (a new ticket's title and criteria; criteria moved off a held ticket onto another or onto the new one), applied in conductor code when that option is chosen. It goes to the operator's inbox. afm files it in the tracker as a `Q: <title>` ticket too only when it names the requirement it would change and sets `only_product_owner`, when the operator asks (`afm decide ask`), or when the pack's `[decisions] in_tracker` lists its `kind` (none by default). `title` is the one-line question (at most 80 characters, ending with `?`); one with none, and a question too long to be one, is not filed until one is written. An answer on the ticket (a comment starting `Answer:` naming an option) counts the same as `afm decide` |
| `ticket_request(summary, description, criteria, blocks, blocked_by)` | Architect, Builders | Ask the conductor to file a follow-up ticket, such as a missing producer |
| `stack_test(test, package)` | Builders, QA | Run one test inside the ticket's stack |
| `run_check(check)` or `run_check(test, package)` | Builders | Run one of the run's checks by name, or one test, on afm's side, and wait for the result however long it takes within the check timeout |
| `pr_section(heading, markdown)` | Builders | Set or replace a named section of the ticket's pull request description; afm writes it on the next push, keeping its own sections (Summary, Acceptance criteria, Checked at the CI step, Tooling changes), which a builder cannot replace |
| `ci_log(check, from, to, search)` | Builders | Read more of a check that failed on the ticket's own pull request than the CI fix prompt quotes: a line range, the lines around a search text, or the log's end |

Tools are filtered per role, so a builder cannot freeze a contract.

`ci_log` exists because a fix prompt quotes only part of a failed check's log, and a builder cannot run gh: a builder given only the last 40 lines of its e2e job, all upload steps, asked the operator twice to paste the failing test. A fix prompt now quotes the job's failed step (the step holding its first `##[error]` line, steps after it such as uploads and cleanup left out), whole when it fits, else the lines around the step's first failure marker (`--- FAIL`, `FAIL`, `Error:`, `✘`, `panic:`) and its last lines, with a note naming each run of lines cut. The conductor keeps each failed check's whole log, Actions' timestamps off and numbered as those notes number them, when it sends a fix round; `ci_log` reads only the builder's own ticket's, from the store, so it needs no GitHub access and cannot read another ticket's checks. A check started by hand on the pull request's head (a `workflow_dispatch` run) is a check run on that commit like any other, and is read the same way.

`pr_section` exists because builders cannot edit their pull request: a requirements review can block the pull request until its description names the follow-up tickets, and a builder that cannot edit it reports blocked. A CI fix round whose failing check's log or review comment asks for description content names the tool in its prompt. A ticket request rejected with a note naming an existing ticket's key sends the builder that key (as a message, or in its resume prompt when the request held the ticket), so it cites the key rather than the decision number.

`run_check` exists because a builder's own shell dies with its session: a full test run was once killed at 69% when the session ended, and the builder reported blocked. The hub files the request as an event; the conductor, which outlives every session, runs the check from its own record of the ticket's checks (written as the build starts), records its output every few seconds for the ticket page (an in-stack check's comes at its end, as docker gives it), and records the result. If the builder stops waiting, the check goes on: asking again waits on the same run, and a result nobody takes goes to the builder's inbox. A builder that still reports blocked only because a check did not finish in its session is not held: afm takes the report as done and the review gate runs every check before QA.

Each result records the commit and worktree the check ran on, as it started and as it finished. When a gate round starts, a check whose last result passed, ran the same command, and found the worktree the same clean commit as it started, as it finished and now, is not run again: the gate counts it as passed and records a `check_reused` event naming that result. Anything else runs as before: a failed result, another commit, a worktree changed before the check, while it ran or since. A change while it ran counts even when the check wrote it, since a builder that stopped waiting may have edited a file the check never built. The gate's own check runs record `check_started` and `check_finished` events by `gate`, with the same trees, so `afm status` and the event log show a ticket in its checks and the next round can reuse them (without this, the gate once re-ran e2e for 25 minutes on the commit the builder had just checked, while the ticket looked idle).

How messages are delivered:

- **To a busy agent:** a check after every tool call (a `PostToolUse` hook) looks for unread messages and adds them to the agent's context beside the tool result (`additionalContext`).
- **To an idle agent:** the conductor resumes its session with the message as the prompt.
- **No quitting with work open:** a check at the end of a turn (a `Stop` hook) refuses to let an agent finish while it has unread blocking messages or an open task (`decision: block`).

An early spike showed both message hooks are needed: a delivered message was ignored in 1 of 10 runs, and the `Stop` hook held the agent every time. So, as built:

- Each agent turn gets a hub token the conductor issues, in its MCP config and its environment (where the hooks read it), revoked when the turn's process ends.
- Delivery marks a message delivered, not handled, and is written to the run's event log, because the injected text never appears in stream-json.
- The `Stop` hook blocks at most 3 times in a row; the fourth stop is let through and the ticket stalls with the message attached.
- The lease hook fails closed (an edit it cannot check is blocked); the message hooks fail open, and the conductor checks for open blocking messages after every turn as a backstop.

## Agent runtimes: Claude Code first, anything later

AgenticForeman does not care which AI runs an agent: the conductor talks to an agent runtime through one adapter interface, the first and only adapter in version 0.x is the Claude Code CLI, and others (the Claude API, other agent CLIs, other model APIs) plug in behind the same interface later.

**What every runtime adapter must provide:**

| Capability | Claude Code CLI adapter (0.x) |
| --- | --- |
| Start an agent in a working directory with instructions, tools and a first prompt | `claude -p` with `--append-system-prompt`, `--mcp-config`, `--settings`, `--plugin-dir` |
| Resume a session with a new message | `--resume <session-id>` |
| Stream events (tool calls, text, end of turn) | `--output-format stream-json` |
| Connect to the hub's tools | MCP |
| Block an edit to an unclaimed surface | `PreToolUse` hook |
| Deliver messages mid-turn | `PostToolUse` hook with `additionalContext` |
| Refuse to finish with work open | `Stop` hook |
| Load skills and repo rules | Plugins, repo `CLAUDE.md` and skills |
| Report usage and auth failures | Usage probe, error parsing (from the wave runner) |

**When a runtime lacks a capability,** the conductor falls back rather than dropping the rule: the push check still blocks unclaimed surfaces, messages wait in the inbox and are put into the next prompt, and an agent that ends with work open is resumed with a reminder. Each adapter declares which capabilities it has, and AgenticForeman refuses a role assignment that needs one it lacks with no fallback.

**Skills and rules stay portable.** Skills are Markdown instructions. The Claude Code adapter loads them as plugins; another adapter passes the same files the way its runtime expects (for example as an instructions file in the worktree).

**Choosing a runtime is configuration,** per role, so a pack could later run builders on one runtime and the reviewer on another:

```toml
[runtimes.claude-cli]
kind = "claude-code-cli"
model = "claude-opus-5-5"

[crew.builder]
runtime = "claude-cli"

[crew.reviewer]
runtime = "claude-cli"
```

The Anthropic terms section applies to the Claude adapters; any other adapter brings its own provider's terms, and each operator uses their own account or key for it.

## Choosing models

Each role, and each kind of small task inside a role, runs on the model the pack names: the strongest model where judgment and code quality decide the outcome, a lighter one for writing and running tests, and the lightest for mechanical work.

| Work | Proposed model | Why |
| --- | --- | --- |
| Requirements review, drafting, architect, DB agent | Opus 5.5 | Judgment: gaps, contracts, schema decisions |
| Builder | Opus 5.5 | Writing the code |
| Reviewer (`branch-review`) | Opus 5.5 | It is the quality gate; a weaker reviewer misses findings |
| QA: write and run tests against the criteria | Sonnet 5.5 | Well-scoped work with a clear pass or fail |
| Mechanical tasks: summarise CI logs, classify a failure, extract fields | Haiku 4.5 | Fast and cheap; nothing is decided on its output alone |

**Inside one agent, too.** A builder on Opus can hand a sub-task ("run the suite and summarise the failures") to a helper agent on a lighter model, defined with the CLI's `--agents` option, and keep its own context for the code.

**Escalation and fallback.** If an agent on a lighter model fails the same task twice, the conductor retries it once on the stronger model before stalling the ticket. If a model is overloaded, `--fallback-model` names the next one to use.

```toml
[models]
strong = "claude-opus-5-5"
mid    = "claude-sonnet-5-5"
light  = "claude-haiku-4-5-20251001"

[crew.builder]   model = "strong"
[crew.reviewer]  model = "strong"
[crew.qa]        model = "mid"
[tasks.ci_summary] model = "light"

[escalation]
retry_on_stronger_after = 2
```

The report shows usage by role and model, so the split can be tuned from real runs. Lighter models likely use less of a plan's limits, which helps when several epics run at once; to be measured in the first runs.

## Sandboxes and databases

Every ticket in building, QA or review gets its own sandbox: a git worktree off the base branch plus a Docker Compose project named after the ticket, with its own database and its own ports.

Measured on a 48 GB Mac with three copies of one service's stack running beside two live waves:

| Measure | Value |
| --- | --- |
| One stack, idle | 122-146 MB |
| One stack under the full integration suite, peak | about 600 MB, 3.6 cores |
| One stack under the suite, average CPU | 0.27 cores |
| Suite duration in the sandbox | 20.6 minutes |

The project describes its stack in `afm.toml`; rules learned while testing on a real service:

- No fixed host ports. Every port is published as `127.0.0.1::<port>` and handed to agents.
- Setup runs inside the project's own network, so a mistake cannot reach another database.
- Helpers hard-wired to the default Compose project must be pointed at the named one.
- Never use start scripts that kill whatever is on a port.
- Tests that assume `localhost:<port>` run inside the stack. afm adds a namespace container to each ticket's stack and puts every service and a check runner in it (`network_mode: service:afm-ns`), so each service answers on `localhost` at its own container port and by its service name, and nothing is published on the host. The runner mounts the worktree, uses an image the run names, and shares a module and build cache across tickets. The namespace has no route out unless the run asks for one, so it cannot reach the operator's own dev services. Builders and QA run one test there through the hub (`stack_test`); agents never run docker. Without a runner, ports are published on `127.0.0.1` and mirrored to IPv6.
- The Docker stack must match the developer stack (no missing Dockerfiles or stub services), or tests fail for reasons unrelated to the change.

**Databases.** Nothing shares a database. The DB agent owns the migrations surface: it allocates migration ids or timestamps across tickets so two branches never claim one version, and reviews every change to an existing table before the builder pushes. Two tickets changing one table are a conflict set unless the DB agent marks the changes independent.

A sandbox is torn down when its ticket is ready. A stalled ticket keeps its worktree and a recovery ref, with its containers stopped.

## Data and cleanup

Working data is deleted on a schedule and the small, useful records are kept: a finished ticket's sandbox, test database and transcripts go, while its decisions, contracts, questions and summary stay, because later agents and people learn from them.

Two kinds of data, often confused:

- **Test databases:** the Postgres (or other) databases inside each ticket's sandbox. Throwaway by design.
- **AgenticForeman's own records:** the hub, a single SQLite file on the operator's machine (a shared Postgres hub only arrives with multi-machine or hosted mode).

| Data | Kept until | Then |
| --- | --- | --- |
| Sandbox containers, volumes and test database | The ticket is ready | Removed at once |
| Stalled or held ticket's sandbox | Triage, or `stalled_keep_days` (default 7) | Containers and volumes removed at once, so a held ticket never keeps tens of GB; worktree removed after the period, recovery ref kept |
| Worktree | The ticket is ready | Reclaimed; the branch lives on in GitHub |
| Images built for a run (producer branches for consumers) | The run ends | Pruned |
| Agent messages, tasks, leases, event stream | The run ends plus `run_keep_days` (default 14) | Deleted from the hub |
| Agent session transcripts (stored by the CLI) | The run ends plus `run_keep_days` | AgenticForeman deletes its own agents' sessions; the CLI's own cleanup setting covers the rest |
| Logs | `log_keep_days` (default 30) | Rotated and deleted |
| Decisions, contracts and their versions, surface maps | Always (small) | Kept per repo: the next epic's architect reads them instead of rediscovering them |
| Question records and how each was applied | Always (small) | Kept; the tracker holds the full ticket anyway |
| Run reports and usage by role and model | Always (small) | Kept for tuning and comparing runs |

Cleanup runs at the end of each run and once a day; `afm gc --dry-run` shows what it would delete. Nothing a person can still act on is deleted: a ticket with an open pull request, a stalled ticket inside its keep period, or a question still open keeps everything it needs.

```toml
[retention]
stalled_keep_days = 7
run_keep_days = 14
log_keep_days = 30
keep_forever = ["decisions", "contracts", "questions", "reports"]
```

## Quality gates and failure handling

The wave runner's hard-won rules carry over as conductor code, not prompt text, so no agent can skip them.

| Gate | When | On failure |
| --- | --- | --- |
| Criteria found | Before planning | Held |
| Requirements current | Before building | Wait for a delta pass |
| Repo's fast checks | Before every push | Builder fixes |
| Surface push check | Before every push | Builder fixes or asks for a lease |
| Integration suite in the sandbox | Before QA | Builder fixes |
| QA against the criteria | Before review | Back to building |
| Independent review, findings re-checked each round | Before the pull request | Back to building |
| Required CI checks reported and green | After the pull request | Same builder session fixes |
| A check whose log shows an infrastructure failure (HTTP 5xx, runner shutdown, cancelled, network timeout, scan failure) | After the pull request, before any fix round | afm reruns it, once more after a backoff, then holds the ticket on an operator decision to re-run or wait; any decision answered "re-run" reruns the failed jobs, never the builder. A check the pack names in `[ci] reviews` whose log GitHub would not serve is not one: the 5xx was GitHub's in reading the log, so it goes to the fix round with the review's comment as its note |
| A failed check whose comment on the pull request carries a blocking review verdict (status BLOCKING, or a must_fix list that is not empty) | After the pull request, before any rerun | Never rerun, whatever its log says: the builder's CI fix round gets the verdict as its note. The "log names none of the changed files" rerun applies only when no such verdict exists, and every rerun event names the rule that decided it |
| Branch, PR title and commit templates read from CLAUDE.md, quoted | At planning | Approved with the plan |
| Branch name and PR title in the repo's shape | At sandbox and pull request | Assembled by code |
| New commit subjects match the commit template | Before every push | Builder commits again |
| Commits already pushed since the base match the commit template, on a worker taking up earlier work | Before the worker's builder runs | Not reworded, as that needs a force push: the worker holds the ticket for a person, naming each commit out of shape |
| No file afm's checks or stack wrote in the worktree (recorded before and after each check) that the builder has not written since the check started (its edits and shell commands are recorded too; a builder's shell command and a check never run at once in one worktree: the command is held, or the check waits for it) | Before every commit, and before every push | Commit refused naming the check run, and afm puts the files back; afm commits any already on the branch back to the base |
| No check or tool output (logs, coverage, build output) the criteria do not ask for | At review | Must-fix finding |
| No rebase or force-push after the first push | Always | Push refused |
| Merge only under the merge policy | Always | Merge refused; ticket waits for approval |

| Failure | Response |
| --- | --- |
| Agent turn runs past its time cap | Kill its process group, resume once with "you were stopped", then stall the ticket |
| A check ends, times out, is stopped, or afm shuts down | Stop every process in the check's process group, so a server it started never answers a later check; afm records each running group and a restart stops any an earlier afm left |
| Agent ends without reporting | Resume once, then stall |
| A builder stalls | Architect decides: new builder, split the ticket, or hold it |
| Login failure or policy refusal | Stop every agent; nothing else can succeed |
| Sandbox fails its health check | Tear down, retry once, then hold the ticket |
| Tracker fetch fails | Stop intake and planning (every ticket would look criteria-less) |
| A running run's ready listing fails or times out | Ride it out: the run keeps building and polling its pull requests, starts no ticket, and lists again after a backoff (one poll, doubling, at most ten polls). Home and `afm status` show it waiting on the tracker with the last error and the next try. After 15 minutes still failing, the run stops (not an afm error), and Home names `afm run --continue <id>` |
| Usage over the weekly cap | Finish current turns, stop cleanly, report |

Every ticket that does not reach ready keeps its worktree and a recovery ref for the morning report.

## Worked example

Three tickets that share one API reach pull requests in about 2.5 hours, with one contract change handled mid-build (times are illustrative).

- **BILL-12** adds an invoice API: it produces `billing.invoice-api`.
- **BILL-13** shows totals on the web account page: it consumes the API.
- **BILL-14** emails a monthly statement: it consumes the API and adds a migration.

| Time | What happens |
| --- | --- |
| 00:00 | Plan: BILL-12 is the foundation ticket; 13 and 14 wait for its contract. The repo briefing is written. |
| 00:05 | Builder A starts BILL-12. Its first task is the contract. |
| 00:20 | The architect checks the draft against 13's and 14's criteria, adds a field 14 needs, and freezes v1. |
| 00:21 | 13 and 14 become ready. The scaler starts builders B and C, one tick apart. |
| 00:30 | Builder C claims the migrations surface; the DB agent grants it with the next timestamp. |
| 00:50 | Builder B asks for a `currency` field. The architect accepts and publishes v2; builders A and C see it on their next tool call and adapt. |
| 01:10 | BILL-12 passes its suite and QA starts on it. |
| 01:25 | BILL-13 reaches QA. It waits more than 5 minutes, so a second QA agent starts. |
| 01:40 | The reviewer finds one issue in BILL-12; builder A fixes it. |
| 02:00 | Three pull requests are open. CI fails on BILL-14 and the same builder session fixes it. |
| 02:30 | All three are ready. Sandboxes are torn down and the morning report is written. |

## Anthropic terms

Driving the user's own unmodified `claude` CLI is allowed, but unattended multi-agent runs on an individual plan are a gray area we must settle in writing before a public release. Read 25 Nov 2026; not legal advice.

Hard rules, from [Claude Code legal and compliance](https://code.claude.com/docs/en/legal-and-compliance.md):

1. **Never touch a login.** Developers "may not collect, store, or intermediate Claude.ai credentials or session tokens". AgenticForeman runs agents through the operator's own CLI on the operator's machine and never reads, copies, mounts or forwards credentials.
2. **Run the CLI unmodified**, with every built-in sign-in method intact.
3. **No paying for, reselling or routing usage** for other people. Each operator uses their own account or API key.
4. **Naming.** We may say AgenticForeman "runs Claude Code", but "Claude Code" and "Anthropic" may not appear in its name or logo or imply endorsement.

The same page allows an end user "signing in to the unmodified Claude Code binary with their own Claude subscription".

The unresolved risk:

- The [Consumer Terms](https://www.anthropic.com/legal/consumer-terms) (effective 8 Oct 2025, covering Free, Pro, Max and Ultra) section 3(7) forbid access "through automated or non-human means, whether through a bot, script, or otherwise", except via an API key "or where we otherwise explicitly permit it". Headless `claude -p` is a documented feature, which may count as that permission; overnight multi-agent runs on a personal plan are the weakest case.
- Plan limits "assume ordinary, individual usage of Claude Code and the Agent SDK", and Anthropic may enforce "without prior notice".

A team on individual plans should run afm on one person's machine and own tickets until that is settled; moving to a Team plan or company API keys is the way to a shared crew, and pricing both against afm's bursty load is still to do.

So AgenticForeman supports API keys, Team or Enterprise plans and individual plans; its docs recommend an API key or a Team or Enterprise plan for unattended or high-concurrency runs; and default concurrency stays low.

## Roadmap and open questions

Version 0.1 proves that two tickets touching one shared surface can be built in parallel without conflicting edits; everything else builds on that.

| Version | Scope | Done when |
| --- | --- | --- |
| 0.1 | Existing tickets only (file tracker and Jira). Architect, up to 2 builders, 1 QA. Plan graph, surface map, leases with hook and push check, contract handshake. Sandboxes for one repo. Pull requests through `gh`. | Two tickets sharing one surface finish without conflicting edits, and the consumer builds against the producer's frozen contract |
| 0.2 | DB agent. Contract change requests. CI failures back to the builder; stalls to the architect. Scaler with QA scale-up, capacity checks and resource readings. API for a UI: projects, settings, agent output, logs. | A 5-ticket run with one contract change reaches ready unattended |
| 0.3 | One command from requirements to tickets: requirements review, the question gate, drafting, clause ledger, delta passes. | A PO's epic becomes answered questions and approved, traced tickets with no manual step |
| Built after 0.3 | Cross-repo runs: one run, plan or project over several repos, each ticket built, shipped and merged in its own repo, contracts frozen in one repo starting consumers in another (see Cross-repo runs). | A two-repo run passes end to end: the integration test, then a smoke run with a dev build before tagging |
| Later | Worker machines (the hive), once plans allow it. Other agent CLIs over the same hub tools. |  |

Tests to run before writing code:

| # | Question | How to settle it |
| --- | --- | --- |
| 1 | Can a session be resumed and cloned from a different worktree? | Create a session in one directory, run `--resume --fork-session` from another |
| 2 | Does a message added after a tool call change a long turn early enough? | Send a blocking message during a 20-tool turn and count the steps until the agent acts on it |
| 3 | Is an architect made of fresh sessions consistent? | Replay 20 recorded decisions and compare the answers |

Decisions still open:

- Anthropic's written position on unattended multi-agent runs with individual plans.
- Licence: Apache-2.0 suggested.
- Name: AgenticForeman, chosen on 26 Nov; its command is afm.
- **Who merges.** Settled on 25 Nov: CI approves or hands back, the person who started the run gets it approved and merges (one command), and the ticket moves to Ready for QA on merge (`merge.owner = "initiator"`). A pack can give that job to a GitHub team instead (proposed: dev).
- **Approval points.** Which steps need a person (drafts, plan, follow-ups) and which run straight through.

This doc is the source of record until code starts; it will then be exported to `~/agenticforeman/docs/design.md` in the repo, which currently holds the older draft 0.2.
