# Contract: GitHub tracker

Package `internal/tracker/githubtracker`: a `tracker.Tracker` over one repository's GitHub issues,
so a team on GitHub needs no other tracker. It is afm's tracker when there is no pack, and a pack
names it with `kind = "github"`. Linear, file and command trackers work as before.

## How afm calls GitHub

- Every call is `gh api` through the operator's own gh login (`github.Client.Call`), so afm never
  reads, copies or forwards a token. A body goes to gh on stdin (`--input -`), never on the command
  line.
- Reads use the gh client's ETag cache, so an unchanged answer does not count against the rate
  limit. The tracker's client reuses no answer without asking, so a write is always read back fresh.
- A rate limit is returned as `*github.RateLimitError` (wrapping `github.ErrRateLimited`) with how
  long to wait. afm does not retry a write on its own, as it may have landed.
- A 404 wraps `tracker.ErrNotFound`.
- The tracker is behind a small interface, `API`, so its tests use an in-memory GitHub and never the
  network.

## Configuration

```toml
[tracker]
kind = "github"
repo = "acme/web"
prefix = "WEB"
project = "Q1"
```

| Field | Meaning |
| --- | --- |
| `repo` | required: where the issues live, as `owner/name` |
| `prefix` | the key prefix, capital letters and digits starting with a letter. Left out, it is the repository's name in capitals with everything but letters and digits taken out, from its first letter (`acme/my-web.app` gives `MYWEBAPP`). A name with no letter needs one given |
| `team` | left out, the prefix; when given, it must equal the prefix, since a repository holds one team's tickets |
| `project` | optional: the milestone pack checks list ready tickets in |
| `ready`, `building`, `review`, `done`, `qa_failed`, `closed` | the status names, as for every tracker |

With no pack, the repository is the run's `--github-repo`, and the prefix is the run's `--team`, or
the repository's name as above when no team is given. A server with no pack finds a ticket's
repository by its key's prefix among the projects it keeps; a prefix no kept project has is not
found, and the error says to keep one with `afm project add`. No repository at all is
`ErrNoGitHubRepo`, whose message names `--github-repo`, `afm project add` and `[tracker] repo`.

## Keys

A key is `<prefix>-<issue number>`: `WEB-42` is issue #42 of the repository. A key with another
prefix, a number that is not one, or the number of a pull request, wraps `tracker.ErrNotFound`.
The issues API lists pull requests too; afm leaves every one out.

## Statuses

GitHub issues are only open or closed, so a status is a label.

| Status | The issue |
| --- | --- |
| ready, building, in review, QA failed, or any other name afm moves a ticket to | open, with the label `status: <name>` |
| done | closed as completed (`state_reason` `completed`) |
| a `closed` status | closed as not planned (`not_planned`) |

- `MoveTo` sets the issue's state and its one status label in a single update, taking off every
  other label starting `status: ` and keeping the rest. Moving out of done or closed reopens it. It
  skips the write when the issue is already there, and reads it back.
- A label afm needs and the repository lacks is made first (grey, `question` purple), then the
  repository's labels are read back. Labels known are kept, so they are looked for once.
- Reading a status: an open issue's first `status: ` label, `""` when it has none (so it is never
  built); a closed issue is done, or, closed as not planned or duplicate, the first `closed` status,
  `Closed` when the pack names none. An issue closed before GitHub kept a reason counts as done.
- `Statuses` lists the open statuses, then done, then the closed ones, each once. A team other than
  the prefix is not found.

## Ready tickets

`ListReady` lists the open issues with the ready status's label, every page (100 at a time, at most
100 pages), in the milestone titled `Project` when it is set (matched without regard to case); a
milestone the repository lacks holds no tickets. It orders them by priority, urgent first and none
last, then by number, and sorts them into ready, blocked and held with the rules every tracker
shares (`tracker.Classify`): no `Acceptance criteria` section is held, an open blocker blocks, a
blocker closed as completed or not planned holds nobody.

Blockers are each issue's `dependencies/blocked_by`. GitHub counts them on each issue
(`issue_dependencies_summary.total_blocked_by`), so an issue with none costs no call. A blocker in
another repository is named `owner/name#number`. A blocker list that fails fails the whole list,
as a partial one could make a blocked ticket look ready.

A keyed query reads each picked issue, whatever its status or milestone, and leaves out a key it
cannot find.

## Tickets

| Ticket field | From |
| --- | --- |
| `ID` | the issue's numeric `id` |
| `Key`, `URL` | the prefix and number; `html_url` |
| `Title`, `Description` | `title`; `body`, with `\r\n` line ends made `\n` |
| `Status` | as above |
| `Project` | the milestone's title |
| `Labels` | every label |
| `Priority` | `priority: urgent` 1, `high` 2, `medium` 3, `low` 4, case aside; the most urgent wins; 0 for none |
| `Parent` | `parent_issue_url`, when it is an issue of the same repository |
| `Assignee`, `Unassigned` | the first assignee's login; `Unassigned` when there is none |

## Writes

Every write is read back before it returns nil; one that did not land wraps `tracker.ErrReadBack`.

| Method | GitHub |
| --- | --- |
| `Comment` | `POST issues/{n}/comments`, then `GET issues/comments/{id}`: on that issue with that body, ends trimmed |
| `Comments` | `GET issues/{n}/comments`, oldest first, each with its author's login |
| `SetDescription` | `PATCH issues/{n}` with `body`, read back ends trimmed |
| `EditCriteria`, `EditRequirements` | rewrite the body's section, keeping the rest |
| `Create` | the parent is read first, so nothing is made under one that is not there; labels and the milestone are made when missing; `POST issues` with title, body, labels (the status's and priority's among them) and milestone; then `POST issues/{parent}/sub_issues` with the new issue's `id`; a done or closed status is a move after. Read back: title, status, milestone, parent, priority, labels, criteria findable |
| `Link` blocks | "from blocks to" is `POST issues/{to}/dependencies/blocked_by` with from's `id`, skipped when there |
| `Link` related | GitHub has no related link: a comment `Related to #N` on each issue naming the other, each skipped when that issue has it |
| `Unlink` | `DELETE issues/{to}/dependencies/blocked_by/{from's id}`; for related, deleting each `Related to #N` comment |
| `FileQuestion` | `tracker.FileQuestion` (create, labelled `question`, under `Parent`; link), then assign |
| `AssignAs` | `PATCH issues/{n}` with the first assignee of another issue of the same repository, read back; `ErrNoAssignee` when that one has none, its author aside |
| `FindQuestion` | the oldest open issue labelled `question`, in the milestone when given, whose body has the marker's line. It lists the label rather than searching, as GitHub's search index lags a new issue |

Once `Create` has made the issue, every later failure (the parent not set, a closing move not
landing, the read-back) returns the ticket's key with an error wrapping `ErrReadBack`, so a
question is never filed twice.

A question is assigned to its parent's first assignee, else the parent's author when a person (not
a bot) wrote it, else the operator gh runs as (`GET user`, read once), parent or not. Assigning
comes last; one GitHub drops (a login without access) returns the ticket with `ErrReadBack`.

## What GitHub cannot do

- No related link: comments stand in for it, as above.
- No workflow: statuses are labels, so a person can put an issue in any status by editing its
  labels, and an issue with two status labels reads as the first.
- No team: the key prefix stands in for it.
- A link across repositories is refused by the server's router (`tracker.ErrUnsupported`); a
  blocker in another repository is still read.
- With no pack, the done status is the pack default, `Done`. A run's `--done-state` other than
  that is a label, not a close.
- No history: the tracker does not implement `HistoryReader`, so a ticket QA sent back is noticed
  as for any tracker without it.

## Endpoints

Checked against docs.github.com (REST API, version 2026-03-10) on 2026-12-21: issues (list, get,
create, update), comments, labels, milestones, sub-issues (`POST issues/{n}/sub_issues` with
`sub_issue_id`, the issue's `id`, not its number) and issue dependencies (`blocked_by` list, add
with `issue_id`, the blocking issue's `id`, remove by `id` in the path). The fields
`issue_dependencies_summary`, `parent_issue_url` and `pull_request` were seen on live public issues
with read-only `gh api` calls.

## Tests

`githubtracker_test.go` and its neighbours run every method against `fake_test.go`, an in-memory
GitHub for one repository, with routes that fail or writes that report success without landing.
`integration_test.go`, behind `//go:build integration`, writes to the scratch repository named by
`AFM_GITHUB_SCRATCH_REPO`, and is skipped without it.
