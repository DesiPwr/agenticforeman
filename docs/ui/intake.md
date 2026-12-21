# Intake page

## By epic

`#/intake` starts an epic with two inputs: the epic key and the PRD's path, a Markdown file in a git
working copy on the server's machine (`POST /epics`). afm reads the version from the document, names
it from the path, and runs review and drafting in the first repo a pack recipe has a folder for, else
the document's own working copy. Below the form, one row per epic (`GET /epics`): epic, PRD, latest
version, stage, tickets created and built.

"Tickets already exist" on the form (`existing: true`, or `afm epic start <key> <prd> --existing`)
starts an epic whose PRD a team reviewed and whose tickets it wrote outside afm. The PRD is
taken in as the tickets' baseline: no review, no drafting, nothing created. Each ticket in the epic's
tracker project, in any status, is linked to the clauses its description names (clause ids of any
version, under "## Requirements" or anywhere; requirement numbers listed under "## Requirements" or
written as "Requirement 4.2", "Req 4.2.1.s2" or "§4.2"). Tickets naming none are linked by the
drafting agent, which reads the PRD and the tickets, writes only its mapping and changes nothing; the
stage reads drafting while it runs. A ticket whose linking could not start (its version was at work)
or failed is tried again at each read until the agent has answered for it. The page lists the tickets under "Tickets", each with its criteria
found, recovered (a list elsewhere in its description, for a person to confirm) or missing, and the
clauses no ticket carries under "Clauses no ticket carries"; nothing drafts them. The epic goes straight
to ready to build. Later versions are deltas as for any epic, never drafted whole again, and tickets
added to the epic in the tracker are picked up at each read of the PRD.

`#/intake/epic/<key>` is one epic (`GET /epics/{epic}`):

- One stage line: reading, reviewing, waiting on N questions, drafting, drafts ready, tickets created,
  ready to build, building (N of M built, with a link to the run or its plan), built (or failed), with
  the latest version's agent lines streamed live. Following the PRD is not a stage: a badge beside the
  stages says "PRD watched, v1.10, read 4 min ago" from the epic's start until it is built, and then
  why it is no longer watched. Drafting shows only while a review or drafting job runs; a latest
  version answered but not drafted reads waiting. The stage counts only the latest version and versions
  with drafts: an older version never drafted that a newer one replaced is marked superseded in
  History, and its questions, stage and drafting are left alone.
- "Start building" (`POST /epics/{epic}/build`) shows once every draft is created and no build of the
  epic is planning, planned or building. It plans every created ticket not done as one run across their
  repos, with each repo's stack recipe from the pack, and opens the plan for approval; nothing builds
  until a person approves it, and approving it starts the run. The first build asks for a kept project
  holding the epic's repos and the run's builders, usage max and weekly cap (6, 0.93 and 0.95 to start
  with), and keeps them for every later build. Tickets later PRD versions add are offered as "Build N
  new tickets", planned into a new run the same way.
- Review's open questions, each with its options, Answer and Ask in the tracker. Answering the last
  one starts drafting by itself.
- One drafts list across versions, each draft with Edit, Drop and Approve, and each change a new
  version proposes with what approving it does: an edit to a ticket not started, or a new ticket for
  one started, built or in QA. A change's Approve (`POST /epics/{epic}/changes/{id}/approve`) goes the
  way approve all does, so a change for a new clause no ticket carries gets a draft to carry it. "Approve all" (`POST /epics/{epic}/approve`) confirms the count and the
  epic, then approves every change and draft and creates the tickets. A change for a new clause a
  ticket already carries, or the ledger marks nothing to build or deferred, is neither counted nor listed, and approve all skips it, saying why. A
  change's Dismiss (`POST /epics/{epic}/changes/{id}/dismiss`) and "Dismiss all changes" (`POST
  /epics/{epic}/changes/dismiss`) ask for a reason and close the change without writing to the tracker.
- "Apply PRD changes without asking" (`PUT /epics/{epic}/settings`, off by default) applies each new
  version's edits and new tickets at once and lists what afm did.
- Following stops by itself once every created ticket is merged, done or QA-passed in the tracker, and
  nothing waits; the page says so, and "Follow the PRD again" (`POST /epics/{epic}/restart`) restarts it.
- History links each version to its version-by-version page.

The views below stay at `#/intake/history` (the Intake page's History link) and `#/intake/<id>`.

## Version by version

The web UI's intake page, wired to the served routes, at `#/intake/history`
and `#/intake/<id>`. It lists the stored requirements documents, starts an intake for an epic, and
shows one intake's stage, questions, ledger and drafts.

## Calls it makes

Every call is one the server serves today (`internal/api/server.go`, `intakedrafts.go` and
`persondecisions.go`). `web/src/api/routes.test.ts` checks each path the API client builds against
the routes those Go files register, so a route the server does not serve fails the web tests.

| Call | Body | Answer | Used for |
| --- | --- | --- | --- |
| `GET /intake` | | `[]IntakeDoc` | the list of documents |
| `POST /intake` | `{"name", "epic", "format": "markdown", "text", "version"}` | `IntakeDoc` | starting an intake from an uploaded Markdown file |
| `GET /intake/{id}/status` | | `IntakeStatus` | the stage, and review's questions |
| `GET /intake/{id}/ledger` | | `IntakeLedger` | every clause and what carries it |
| `GET /intake/{id}/drafts` | | `[]Draft` | the drafts, `[]` before drafting |
| `POST /intake/{id}/draft` | `{"repo"}` | `IntakeDraft` | starting review, then drafting when no question is open; it answers once the work has started |
| `GET /intake/{id}/events` | | event stream | the agents' lines and tools, and the stage moving |
| `POST /decisions/{id}/answer` | `{"option", "note"}` | `PersonDecision` | answering a review question in place |
| `PUT /intake/{id}/drafts/{draft}` | `{"title", "criteria": [string]}` | `Draft` | editing a draft |
| `POST /intake/{id}/drafts/{draft}/approve` | | `Draft` | approving a draft |
| `POST /intake/{id}/drafts/{draft}/drop` | | `Draft` | dropping a draft |
| `GET /projects` | | `[]Project` | the kept projects to plan with |
| `POST /runs` | `{"ProjectName", "Project": epic, "Tickets": [keys]}` | `Run` | planning one repo's ticked tickets, once per repo |

The upload accepts only Markdown (`.md`, `.markdown`), the one format `POST /intake` reads; the page
refuses any other file before it sends anything.

## Stages

The page reads the stage from `GET /intake/{id}/status`:

| Server stage | Page shows |
| --- | --- |
| `indexed` | Not reviewed yet, with a repo field and a button that runs `POST /intake/{id}/draft` |
| `waiting` | Waiting on N questions, each open one answered in place through `POST /decisions/{id}/answer` |
| `reviewing`, `drafting` | Which, since when, and the Activity list of the agents' lines and tools, streamed from `GET /intake/{id}/events`; no button |
| `failed` | The error, with the repo field and button to start again |
| `ready` | Every question answered, with the same button to draft |
| `uncarried`, `drafted` | The ledger and drafts; a person edits, drops or approves each draft |
| `uncarried` or `drafted`, with every draft not dropped in the tracker | Created, with the ticket keys and planning |

Created is not a server stage: the page reads it from the drafts, when every draft that is not
dropped is `created` or `held`. When a decision on the last waiting draft creates the tickets, the
answer is the draft as created, and the page reads the intake again.

Planning groups the created keys (not the held ones) by the repo each draft was drafted for, each
with a checkbox per ticket, all ticked to start with. Each group picks a kept project whose repo
matches: its name, GitHub repository or folder, in full or by the last part. Plan starts one run
per group with any ticked ticket, the epic as its tracker project and the ticked keys as its
tickets, the same call the board's new run form makes for picked tickets. Each run plans first and
waits for a person to approve the plan, linked from the page. A group with no matching project
starts nothing and links to `#/projects?new=<repo>`, a new project prefilled with the repo. The
server refuses a run holding a ticket drafted for another repo, so a ticket is never planned into
another repo's run whatever sends it.

The Plans page has the same picker as New run: a kept project, then its ready tickets from the
tracker (`GET /projects/{name}/ready`), all ticked, then Plan.

The types are in `web/src/api/types.ts`; the server's shapes are in `docs/contracts/intake-drafts.md`.
