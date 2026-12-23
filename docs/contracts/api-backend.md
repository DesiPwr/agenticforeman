# Contract: api.backend

Package `internal/api` (server.go, types.go, client.go, plans.go) and its backend in
`internal/app/app.go`. One version added a ticket's timeline; the next adds two
reads of decisions put to a person, below, and an `applied` list on each such decision; v3
adds an `actor` to each timeline step; later versions add the intake calls at the end, then intake
deltas, the clause ledger and proposals after them, then make drafting wait for review's questions
and add `GET /intake/{id}/status` and three fields on a decision, at the end, and last keep drafts
and add `GET /intake/{id}/drafts` and `GET /intake/{id}/ledger`. Every other call is unchanged.

## GET /tickets/{key}/timeline?run=

A ticket's steps from planning to merge, oldest first, for any client. `run` is a run id or
empty for the latest run, as for `GET /tickets/{key}`.

Answer: a JSON list of steps, `[]` when there are none. Each step has exactly five fields:

| Field | Type | Meaning |
| --- | --- | --- |
| `at` | string, RFC 3339 time | when the step happened |
| `kind` | string | one of the kinds below |
| `title` | string | one line, such as `Fix round 1` |
| `detail` | string | a sentence about the step |
| `actor` | object | who did it, below |

Kinds: `planned`, `lease`, `contract`, `build`, `qa`, `review`, `pr`, `ci_rerun`, `ci_fix`,
`base_merge`, `merged`, `waiting`, `held`, `stalled`, `resumed`. A client must accept a step of any of
them; no other kind is sent.

The steps are built from the run's recorded events about the ticket (those it is the subject
of, and those whose JSON body names it in `ticket`), the same ones the web ticket page shows,
plus the run starting and the pull request opening. Steps at the same time keep the order
they were recorded in.

| Kind | Built from |
| --- | --- |
| `planned` | the run starting; `decision_applied` rewriting the ticket's criteria, or keeping its work because they only drop something |
| `lease` | `lease_granted`; `decision_applied` granting a lease to extend a contract |
| `contract` | `contract_change_requested`, `contract_change_accepted`, `contract_change_refused`, `contract_paused`; `decision_applied` asking for a contract's next version |
| `build` | the ticket's first builder `agent_session`, `report`; `builder_question`, `question_answered`, `question_passed`, `question_raised` (a builder's question to the architect and how it was settled) |
| `qa` | `qa_findings` |
| `review` | `review_findings`, `pr_approved`, `pr_changes_requested` |
| `pr` | the pull request opening, `ci_failed`, `ci_passed`, `pr_closed` |
| `ci_rerun` | `ci_rerun`, `ci_retitle` (a check refused the pull request's title; afm retitled it and ran the check again) |
| `ci_fix` | `ci_fix_round` |
| `base_merge` | `base_merged` |
| `merged` | `operator_merged`, `pr_merged`, `merge_noticed` |
| `waiting` | `capacity_waiting` (a wait for the machine, never for a person: the run goes on) |
| `held` | `stall_held`, `merge_waiting` |
| `stalled` | `stalled`, `ci_stalled` |
| `resumed` | `resume_asked`, `resumed`, `stall_retry`; `decision_applied` sending the ticket back to building or resuming it |

A `decision_applied` step's title names the decision and its detail starts "Decided by" and who
answered it. No field or kind is added for it.

Errors: an unknown run or ticket is 404; a run that is not a number or `latest` is 400; a
missing or wrong token is 401.

## Who did a step

Added in v3, which relaxed the first timeline's "four fields and nothing more" so
`afm timeline` can print who did each step. `actor` has:

| Field | Type | Meaning |
| --- | --- | --- |
| `kind` | string | `agent` (one of afm's agents), `afm` (afm itself) or `person` |
| `role` | string, left out unless `kind` is `agent` | `builder`, `qa`, `reviewer`, `architect` or `db` |
| `name` | string, left out when unknown | the agent's name, such as `builder-ABC-1`, or the person's |

| Actor | Steps from |
| --- | --- |
| builder | the builder `agent_session`, `report`, `contract_change_requested`, `ci_fix_round` |
| architect, or the DB agent for its own surfaces | `contract_change_accepted`, `contract_change_refused` (their bodies now carry the deciding `agent`) |
| architect | `stall_retry` |
| qa | `qa_findings` |
| reviewer | `review_findings` |
| person, by name | `operator_merged` (who ran `afm merge`, `$USER` or `operator`; `MergeOptions.By`), `pr_approved` and `pr_changes_requested` (the GitHub reviewers), `merge_noticed`, `resume_asked`, `resumed`, `decision_applied` |
| person, no name | `pr_merged` (GitHub does not say who merged), and an `operator_merged` recorded before afm named who merged |
| afm | the run starting, the pull request opening, and every other step |

## Go

- `type TimelineStep struct { At time.Time; Kind, Title, Detail string; Actor Actor }`, JSON
  `at`, `kind`, `title`, `detail`, `actor`.
- `type Actor struct { Kind, Role, Name string }`, JSON `kind`, `role`, `name`; constants
  `ActorAgent`, `ActorAFM`, `ActorPerson`.
- `Backend.TicketTimeline(ctx, run RunRef, key string) ([]TimelineStep, error)`: an unknown run
  or ticket wraps `ErrNotFound`.
- `(*Client) TicketTimeline(ctx, run RunRef, key string) ([]TimelineStep, error)`

## Decisions for a person: GET /decisions/{id} and GET /tickets/{key}/decisions

For the decision card in the inbox and on a ticket's page. `GET /decisions/{id}` is
one decision, open or answered; `GET /tickets/{key}/decisions` every run's decisions whose
`tickets` name the key, newest first, `[]` when none. Each is the `PersonDecision` that
`GET /decisions/open` and `POST /decisions/{id}/answer` already answer with, plus two fields:

| Field | Type | Meaning |
| --- | --- | --- |
| `applied` | list, `[]` when none | what afm did with the answer, oldest first, from the `decision_applied` events of every run |
| `applied_at` | string, RFC 3339 time, left out until then | when afm finished applying it |

Each `applied` step has `at`, `run_id`, `ticket`, `step` (`criteria`, `kept`, `sent_back`,
`contract`, `lease` or `resumed`) and `detail`, a sentence. An open decision has none.

Errors: an unknown decision is 404; an id that is not a positive number is 400.

- `Backend.Decision(ctx, id int64) (PersonDecision, error)`: an unknown one wraps `ErrNotFound`.
- `Backend.TicketDecisions(ctx, key string) ([]PersonDecision, error)`
- `(*Client) Decision` and `(*Client) TicketDecisions`, the same.

## Intake: POST /intake, GET /intake and GET /intake/{id}/clauses

A requirements document is stored as clauses, so every later step can trace
to them. `afm intake <doc> --epic <key>` reads the file on the caller's machine and sends its
text; `afm intake show <id>` prints its clauses.

`POST /intake` takes an `IntakeRequest`:

| Field | Type | Meaning |
| --- | --- | --- |
| `name` | string | the document's name, such as `prd-billing`: lower case letters, digits and `-` |
| `epic` | string | the epic the document is for, such as `ABC-10` |
| `format` | string | `markdown`; other formats are refused with 400 until their reader ships |
| `text` | string | the document |
| `version` | string, optional | the version, when the document does not say it or to confirm it |
| `by` | string, optional | who sent it; the server fills it as for other calls |

The version is read from the document: front matter `version: 1.3`, or a line such as
`Version: 1.3` or `**Version:** v1.3`. A leading `v` is dropped, so `1.3` and `v1.3` are one
version. With neither the document's nor `version` it is refused; when both are given and
differ it is refused.

Answer: the stored `IntakeDoc`:

| Field | Type | Meaning |
| --- | --- | --- |
| `id` | number | the intake id |
| `name`, `epic`, `format` | string | as sent |
| `version` | string | without a leading `v`, such as `1.3` |
| `clauses` | number | how many clauses it was split into |
| `by` | string | who sent it |
| `created` | string, RFC 3339 time | when it was stored |

`GET /intake` lists every stored document, newest first, `[]` when none.

`GET /intake/{id}/clauses` lists one document's clauses in document order, `[]` when none.
Each `Clause`:

| Field | Type | Meaning |
| --- | --- | --- |
| `id` | string | `<name>@v<version>#<requirement>.s<n>`, such as `prd-billing@v1.3#4.2.1.s2` |
| `requirement` | string | the requirement number, such as `4.2.1`, or `4.2.1.a` for a lettered item in it |
| `sentence` | number | n, from 1 within the requirement |
| `label` | string, left out when none | the labelled line it came from, such as `Scope` |
| `text` | string | the sentence, or one table row as `Header: cell; Header: cell` |

### How Markdown is split

- A requirement starts at a heading whose text starts with a number (`## 4`, `### 4.2.1 Totals`),
  or at a line, list item or bold run starting with a dotted number (`4.2.1 The system ...`,
  `- **4.2.1** ...`). It ends at the next requirement or at any heading without a number.
  A heading's title is not a clause.
- A number may end in a letter (`4.2.1a`). A list item `a)`, `(a)` or `a.` inside a requirement
  is the lettered requirement `4.2.1.a`, numbering its own sentences from 1.
- Every other paragraph and list item in a requirement, at any depth, adds its sentences to it.
- A labelled line (`**Scope:** text`, `Scope: text`) adds its sentences with that label.
- A table adds one clause per body row.
- Text outside a requirement, and code blocks, are not clauses.

### Errors

| Case | Status |
| --- | --- |
| the same name and version already stored | 409, naming the intake id that has it |
| no name, epic or text; a bad name; no version; versions that differ; an unknown or unshipped format | 400 |
| an unknown intake id | 404 |
| an id that is not a positive number | 400 |
| a missing or wrong token | 401 |

### Go

- `type IntakeRequest struct { Name, Epic, Format, Text, Version, By string }`
- `type IntakeDoc struct { ID int64; Name, Epic, Format, Version string; Clauses int; By string; Created time.Time }`
- `type Clause struct { ID, Requirement string; Sentence int; Label, Text string }`
- `Backend.Intake(ctx, r IntakeRequest) (IntakeDoc, error)`: a stored version wraps `ErrConflict`,
  a bad request `ErrInvalid`.
- `Backend.IntakeDocs(ctx) ([]IntakeDoc, error)`
- `Backend.IntakeClauses(ctx, id int64) ([]Clause, error)`: an unknown id wraps `ErrNotFound`.
- `(*Client) Intake`, `(*Client) IntakeDocs` and `(*Client) IntakeClauses`, the same.

Readers for other formats live in `internal/intake` behind
`type Reader interface { Read(text []byte) (Document, error) }`, chosen by `intake.ReaderFor(format)`.

## Intake drafting: POST /intake/{id}/draft

Runs review, then draft, on a stored document, each on afm's built-in prompt or
the pack's `[intake]` skill, and answers once both have written output that meets the intake output
contract (docs/design.md). `afm intake draft <id> [--repo <dir>] [--pack <dir>]` calls it.

Body: `{"repo": "/abs/repo", "pack": "/abs/pack"}`, both optional. `repo` is a folder on the
server's machine; given, it is recorded for the intake in place of any before; left out, the
intake's recorded repo is used. An intake records the repo it is reviewed against: a delta
inherits its previous version's, and one taken in by following gets the follow's. `pack` defaults to
the server's. Answer: `IntakeDraft`, `{"id", "dir", "questions", "drafts", "ledger"}`, where the
last three are the contract's `questions.json`, `drafts.json` and `ledger.json` as read.

| Case | Status |
| --- | --- |
| no repo given and none recorded, an id that is not a positive number, a body that is not JSON | 400, before any agent runs |
| output that breaks the contract | 400, naming the file and the field |
| an unknown intake id | 404 |

Go: `type IntakeDraftRequest struct { Repo, Pack string }`,
`type IntakeDraft struct { ID int64; Dir string; Questions intake.Questions; Drafts intake.Drafts; Ledger intake.Ledger }`,
`Backend.IntakeDraft(ctx, id int64, r IntakeDraftRequest) (IntakeDraft, error)` and `(*Client) IntakeDraft`.

## Intake deltas, the clause ledger and proposals

A new version of a document is compared with the kept one, and only its changed
clauses are drafted. `afm intake <doc> --epic <key> --delta-from v1.3` sends `delta_from`.

### POST /intake with `delta_from`

`IntakeRequest` gains `delta_from` (string, optional): the kept version to compare with, with or
without a leading `v`. It must be the latest version of the document kept, else 409 naming the
latest; an unknown version is 404.

Clauses are compared requirement by requirement. A clause with the same label and words is
unchanged wherever it moved in its requirement. The rest pair in order with an old clause of the
same label (plain sentences with plain ones) as changed; any still left are added or removed.
Unchanged clauses' ledger entries move to their new ids, so a ticket carrying only unchanged
clauses is current and `afm plan` does not leave it out. A changed or removed clause's entries stay
on the old version until its proposal is approved.

The answer is the `IntakeDoc` with `delta_from` (the version compared with) and `delta`:

| Field | Type | Meaning |
| --- | --- | --- |
| `from` | string | the version compared with |
| `unchanged` | number | how many clauses are unchanged |
| `changed` | `[{old: Clause, new: Clause}]` | the clauses reworded, `[]` when none |
| `added`, `removed` | `[]Clause` | in the new version only, in the old only |
| `proposals` | `[]Proposal` | the changes drafted for only the changed, added and removed clauses |
| `report` | `[{old?: Clause, new?: Clause, tickets, recommendation, why}]` | each changed, added and removed clause, who carries it, and `no work` or `new ticket` |

Proposals: `edit` for each ticket carrying a changed clause, `ticket` (a new ticket) for a changed
clause no ticket carries and for each added clause, `remove` for each ticket carrying a removed
clause. None is drafted for a clause already settled: one changed only in case, spacing or
punctuation, one whose statement another ticket already carries, or a removed one the new version
still states. Their ledger entries move to the new version with the intake. Taking a delta in writes
nothing to the tracker and resumes no ticket.

`IntakeDoc` gains `delta_from` everywhere it is returned, empty for a document taken in whole.

### Proposal

| Field | Type | Meaning |
| --- | --- | --- |
| `id` | number | the proposal id |
| `intake` | number | the intake (the new version) that proposed it |
| `kind` | string | `edit`, `ticket` or `remove` |
| `ticket` | string, left out when none | the ticket changed; for `ticket`, empty until approved |
| `old_clause`, `old_text` | string, left out when none | the clause before, and its words (`Label: text`) |
| `new_clause`, `new_text` | string, left out when none | the clause after, and its words |
| `state` | string | `proposed` or `approved` |
| `decided_by`, `decided` | string, RFC 3339 time; left out until decided | who approved it, and when |

### Ledger

`GET /intake/{id}/clauses` gains `ledger` on each `Clause`, left out when empty: `[]LedgerEntry`.

`POST /intake/ledger` takes a `LedgerEntry` and answers it back:

| Field | Type | Meaning |
| --- | --- | --- |
| `clause` | string | a clause id kept in some intake |
| `ticket` | string, optional | the ticket carrying it; required when `state` is `carried`, absent otherwise |
| `state` | string | `carried`, `nothing` (nothing to build) or `deferred` |
| `reason` | string, optional | required for `nothing` and `deferred` |

### GET /intake/{id}/proposals and POST /intake/proposals/{id}/approve

`GET /intake/{id}/proposals` lists a delta's proposals in the order drafted, `[]` when none.

`POST /intake/proposals/{id}/approve` takes `{"ticket"?: string, "by"?: string}` and answers the
approved `Proposal`. Approving applies it to the ledger: `edit` moves its ticket from the old clause
to the new, `remove` drops the ticket from the old clause, `ticket` makes the named ticket carry the
new clause. A `ticket` proposal approved with no `ticket` creates one first, and stays proposed when
that fails.

The answer's `tracker` says what reached the tracker: `action` (`updated`, `follow_up`, `created`,
`commented` or `none`), the key `created`, and `unassigned`, why a created ticket has no assignee.
An open ticket is edited or, for a removal, commented, even if an earlier pull request for it merged,
and a builder at work on it or queued to be is told. Work under way that no builder can be told of (in
review, or in an ended or holding run and unmerged) is not edited: it gets a follow-up ticket that
waits for it, and a comment naming that. A finished one (done, in a QA status other than a failed
one, or merged by afm and not since moved back to the pack's ready, building, review or QA failed
status) is not written to at all and gets a follow-up ticket. A created ticket goes under the epic and
to the epic's assignee. `POST /intake/{id}/approve` on a delta does the same for its drafts and lists
those left unassigned in `unassigned`.

The inbox item of a followed document's new version takes the options `approve` (every open
proposal) and `dismiss` (all of them, with a reason).

### GET /intake/{id}/delta

Added so a delta's page shows what it found after the answer to `POST /intake` is gone.
It answers the `delta` above for the intake that delta kept, compared again from the two versions'
kept clauses, with its proposals as they stand now and the `report` kept when it was taken in. An
intake taken in whole, or unknown, is 404.

### Planning

`afm plan` leaves out, naming each clause and its document's latest version, any ticket carrying a
clause whose document has a newer version kept. A plan of picked tickets none of which is left is
refused.

### Errors

| Case | Status |
| --- | --- |
| `delta_from` not the latest kept version; a proposal already approved | 409 |
| `delta_from`, a clause, an intake or a proposal unknown | 404 |
| a ledger entry whose ticket or reason does not fit its state | 400 |
| an id that is not a positive number | 400 |

### Go

- `IntakeRequest.DeltaFrom string`; `IntakeDoc.DeltaFrom string` and `IntakeDoc.Delta *IntakeDelta`
- `type IntakeDelta struct { From string; Unchanged int; Changed []ClauseChange; Added, Removed []Clause; Proposals []Proposal; Report []ClauseReport }`
- `type ClauseReport struct { Old, New *Clause; Tickets []string; Recommendation, Why string }`
- `type ClauseChange struct { Old, New Clause }`
- `type Proposal struct { ID, Intake int64; Kind, Ticket, OldClause, NewClause, OldText, NewText, State, DecidedBy string; Decided time.Time }`
- `type LedgerEntry struct { Clause, Ticket, State, Reason string }`; `Clause.Ledger []LedgerEntry`
- `type ApproveRequest struct { Ticket, By string }`
- `Backend.SetLedger(ctx, e LedgerEntry) error`
- `Backend.IntakeProposals(ctx, id int64) ([]Proposal, error)`
- `Backend.ApproveProposal(ctx, id int64, r ApproveRequest) (Proposal, error)`
- `Backend.IntakeDelta(ctx, id int64) (IntakeDelta, error)`
- `(*Client) SetLedger`, `(*Client) IntakeProposals`, `(*Client) IntakeDelta` and `(*Client) ApproveProposal`, the same.
- `intake.Diff(old, new []Clause) Delta` and `intake.Draft(name, from, to string, d Delta, carriers map[string][]string) []Proposal`.

## Intake questions: drafting waits, and GET /intake/{id}/status

Review's questions for people become decisions for a person with no run, so they
reach the decisions inbox (`GET /decisions/open`, `afm inbox`, `afm decide`, the UI's cards) beside
the runs' own, and drafting waits until every one is answered.

### POST /intake/{id}/draft, changed

- The first call runs review and keeps its questions, then stops if any is open. Review runs once
  per intake: later calls skip it.
- While a question is open the answer has `"waiting": true` and empty `drafts` and `ledger`; no
  draft agent runs.
- Once every question is answered, a call runs draft. Drafting reads each clause with the answers
  recorded against it (`answers` in `clauses.json`, docs/design.md).
- `IntakeDraft` gains `decisions` (`[]PersonDecision`, review's questions, open or answered, `[]`
  when none) and `waiting` (bool).

### Decisions with no run

A `PersonDecision` gains three fields, left out for a run's decision:

| Field | Type | Meaning |
| --- | --- | --- |
| `intake_id` | number | the intake whose review asked it; its `run_id` is 0 |
| `clauses` | list of clause ids | the clauses the answer settles; the answer is recorded against each |
| `owner` | string | who decides it, such as `product` |

An intake question's `tickets` is its epic, `hold` is `[]` and `asker` is `intake-review`. Answering
it (`POST /decisions/{id}/answer`) records no run events and tells no agent; its `applies` says
whether drafting may start. With `[intake] questions = "tracker"` in the pack, each is also filed in
the pack's tracker as a question ticket blocking the epic, and the sweep reads an answer given there.

A question review found already asked in an open tracker ticket (`tracker_key` in `questions.json`)
has that ticket as its `tracker_key` from the start, whatever `[intake] questions` says, and is
never filed. The sweep fills its `tracker_url` from the tracker and reads its comments as for a
filed one. Two more fields, on any decision with a tracker ticket:

| Field | Type | Meaning |
| --- | --- | --- |
| `tracker_answer` | string | an `Answer:` comment on the ticket that names none of the options, left out when none; afm does not guess, and the decision stays open for a person to pick |
| `tracker_answer_by` | string | who wrote it |

In Go, `PersonDecision` gains `TrackerAnswer, TrackerAnswerBy string`.

Every decision has a `kind` (string): `product`, `ticket-request` or `operator`, which says who
decides it (the pack's `[decisions] in_tracker` files the kinds it lists, none by default). In Go,
`PersonDecision` gains `Kind string`.

Every decision also carries how it reaches the tracker:

| Field | Type | Meaning |
| --- | --- | --- |
| `title` | string | the asker's one-line question, at most 80 characters ending with `?`; a question ticket is titled `Q: <title>` |
| `needs_title` | bool | it has no one-line question and its `question` is too long to be one, so asking it needs a title |
| `requirement` | string | the requirement it would change, such as `Billing PRD 1.3, clause 4.2` |
| `only_product_owner` | bool | only the product owner can decide it; with `requirement` it is filed in the tracker without a person asking |
| `in_tracker_because` | string | why its ticket was filed: `asked`, `product-owner`, `kind` or `intake` |

In Go, `PersonDecision` gains `Title, Requirement, InTrackerBecause string` and
`NeedsTitle, OnlyProductOwner bool`.

### POST /decisions/{id}/ask

Asks one open decision in the pack's tracker, when a person clicks or runs `afm decide ask <id>`,
whatever `[intake] questions` says. It files the question as `questions = "tracker"` does (summary,
the question label, context with the owner, options with the recommended one marked, blocking the
epic or the first held ticket) and links the decision to the new ticket, whose answer then settles
it as for any linked ticket. The person can still answer in afm, which leaves the ticket alone. The
body, optional, is `{"title": "<one-line question>?"}`, kept as the decision's title; a decision
with no one-line question and no title in the body is refused with 400 and nothing is filed.
`Backend.AskDecision(ctx, id, AskOptions)` and `(*Client) AskDecision` take it. Answer: the `PersonDecision` with its `tracker_key` and `tracker_url`, plus `asked`, a sentence
naming the ticket. A decision already linked to a ticket files none: the answer names that ticket.

Two more fields:

| Field | Type | Meaning |
| --- | --- | --- |
| `can_ask` | bool | on `PersonDecision` and a decision's `InboxItem`: the decision is open, has no tracker ticket, and the pack's tracker can file one; left out otherwise |
| `asked` | string | on the ask's answer only: where it is asked, and who the question is assigned to, or that it has no assignee |

Errors: an answered decision with no ticket is 409; a tracker that cannot file questions (none
configured, or Linear with no `LINEAR_API_KEY`) is 400; an unknown decision is 404.

### POST /decisions/{id}/applied

Marks an answered decision applied, when a person already carried out its answer by hand and runs
`afm decide applied <id> [note]`. The body is `{"note": "<what they did>", "by": "<who>"}`, both
optional (`by` defaults as for an answer). afm records `applied_at`, `applied_by` and
`applied_note` and never applies the answer: every run reads only answers not yet applied.
`Backend.MarkDecisionApplied(ctx, id, AppliedOptions)` and `(*Client) MarkDecisionApplied` take it.
Answer: the `PersonDecision`, with `applied_by` and `applied_note` (left out on one afm applied).
Errors: a decision still open, or applied already, is 409; an unknown decision is 404.

`GET /intake/{id}/clauses` gains `answers` on each clause: one line for each answered question about
it, `"<question> Answered by <who> (decision <id>): <option>."` and its note, left out when none.

`GET /inbox` for the latest run, on a server with no runs yet, answers the open decisions and the
plans waiting rather than 404, since intake comes before any run.

### GET /intake/{id}/status

Answer: `IntakeStatus`:

| Field | Type | Meaning |
| --- | --- | --- |
| `id`, `name`, `version`, `epic` | | as for `IntakeDoc` |
| `stage` | string | `indexed` (not reviewed), `waiting` (questions open) or `ready` (every question answered) |
| `open` | number | how many questions are open |
| `questions` | `[]PersonDecision` | review's questions, in the order asked, `[]` when none |
| `repo` | string, omitted when none | the folder the intake is reviewed and drafted against |
| `repos` | `[]RepoChoice`, only while `repo` is empty | the pack's stack recipes' repos to pick from: `{"recipe", "github", "dir"}`, `dir` the folder a kept project with that GitHub repo uses, omitted when none does |

`afm intake status <id>` prints it. Errors: an unknown intake is 404; an id that is not a positive
number is 400.

### Go

- `type IntakeStatus struct { ID int64; Name, Version, Epic, Stage string; Open int; Questions []PersonDecision }`;
  constants `IntakeIndexed`, `IntakeWaiting`, `IntakeReady`.
- `IntakeDraft` gains `Decisions []PersonDecision` and `Waiting bool`; `PersonDecision` gains
  `IntakeID int64`, `Clauses []string`, `Owner string`; `Clause` gains `Answers []string`.
- `Backend.IntakeStatus(ctx, id int64) (IntakeStatus, error)`: an unknown id wraps `ErrNotFound`.
- `(*Client) IntakeStatus`, the same.

## Intake drafts and the ledger: GET /intake/{id}/drafts and GET /intake/{id}/ledger

`POST /intake/{id}/draft` now keeps what drafting wrote: its tickets as drafts in
afm (not the tracker), replacing earlier drafts, and its `nothing_to_build` and `deferred` marks as
ledger entries `nothing` and `deferred`. Its answer gains `uncarried`, `[]string`, the clauses left
uncarried. A ticket in `drafts.json` now needs `size`, `S`, `M` or `L`; a clause `ledger.json`
leaves out is no longer refused but kept as uncarried; a `carried` entry must name tickets that cite
the clause.

`GET /intake/{id}/drafts` lists the drafts in the order drafted, `[]` before drafting. Each `Draft`:

| Field | Type | Meaning |
| --- | --- | --- |
| `id` | string | the draft's id, such as `T1` |
| `summary` | string | the ticket's summary (the contract's `title`) |
| `kind` | string | `foundation` or `consumer` |
| `repo` | string | the repo it is built in |
| `size` | string | `S`, `M` or `L` |
| `criteria` | `[]string` | acceptance criteria |
| `depends_on` | `[]string` | other drafts' ids, `[]` when none |
| `clauses` | `[]string` | the clause ids it carries |

`GET /intake/{id}/ledger` answers `IntakeLedger`:

| Field | Type | Meaning |
| --- | --- | --- |
| `id` | number | the intake id |
| `rows` | `[]LedgerRow` | every clause in document order |
| `uncarried` | `[]string` | clause ids with status `uncarried`, `[]` when none |
| `flagged` | `[]string` | clause ids with a flag, `[]` when none |

Each `LedgerRow`:

| Field | Type | Meaning |
| --- | --- | --- |
| `clause` | `Clause` | the clause, without `ledger` or `answers` |
| `status` | string | `carried`, `nothing`, `deferred` or `uncarried` |
| `drafts` | `[]string`, left out when none | drafts citing the clause |
| `tickets` | `[]string`, left out when none | tickets recorded against it with `POST /intake/ledger` |
| `reason` | string, left out when none | for `nothing` and `deferred` |
| `flags` | `[{"draft", "criterion"}]`, left out when none | a draft citing the clause whose criterion keeps behaviour unchanged where the clause talks of it |

A clause is `carried` when a draft cites it or a ticket is recorded against it, which wins over any
mark; else `nothing` or `deferred` as marked, with a reason; else `uncarried`. A person marks one
with `POST /intake/ledger` (`afm intake mark <clause-id> nothing|deferred --reason <why>`); a mark
without a reason is refused with 400.

`GET /intake/{id}/status` gains two stages after `ready`: `uncarried`, drafted with clauses still
uncarried, listed in a new `uncarried` field, and the intake does not move on; and `drafted`, every
clause carried, nothing to build or deferred.

`afm intake show <id> --ledger` prints the ledger: each clause with what carries it, its text and
its flags, then the counts and the clauses holding the intake back.

Errors, for both: an unknown intake is 404; an id that is not a positive number is 400.

### Go

- `type Draft struct { ID, Summary, Kind, Repo, Size string; Criteria, DependsOn, Clauses []string }`
- `type LedgerRow struct { Clause Clause; Status string; Drafts, Tickets []string; Reason string; Flags []intake.Flag }`
- `type IntakeLedger struct { ID int64; Rows []LedgerRow; Uncarried, Flagged []string }`
- `IntakeDraft` gains `Uncarried []string`; `IntakeStatus` gains `Uncarried []string`; constants
  `IntakeUncarried`, `IntakeDrafted`; `intake.DraftTicket` gains `Size string`.
- `Backend.IntakeDrafts(ctx, id int64) ([]Draft, error)` and
  `Backend.IntakeLedger(ctx, id int64) (IntakeLedger, error)`: an unknown id wraps `ErrNotFound`.
- `(*Client) IntakeDrafts` and `(*Client) IntakeLedger`, the same.

## Intake work in the background: stages and GET /intake/{id}/events

`POST /intake/{id}/draft` now answers once review or drafting has started, with
`started` set to `reviewing` or `drafting` and the rest of `IntakeDraft` empty. The work runs on in
the server until it ends or the server stops, so the caller hanging up does not stop it. A reviewed
intake with a question open starts nothing and answers `waiting: true` as before. An intake already
at work is 409.

`GET /intake/{id}/status` gains three stages, which win over the others while they hold:
`reviewing` and `drafting`, the agents at work, and `failed`, the last review or drafting failed.
It gains `started_at`, when that stage began, and `error`, why it failed. A failed intake starts
again with `POST /intake/{id}/draft`; a review that failed runs again. A stage recorded as running
that this server is not running (the server stopped mid-way) is shown as `failed`, saying so.
`GET /intake` gives each document the same `stage` and `started_at`, left out when its agents are
not at work and did not fail.

`GET /intake/{id}/events` streams the intake's own events as server-sent events, as `GET /events`
does a run's, resuming with `?after=<id>` or `Last-Event-ID`. Each is an `Event` with `intake_id`
set and `run_id` 0:

| Kind | Subject | Body |
| --- | --- | --- |
| `intake_stage` | empty | `{"stage", "error"}`: `reviewing`, `drafting`, `finished` or `failed` with its error |
| `agent_text`, `agent_tool_use`, `agent_session`, `agent_turn_end` | the agent's role, `intake-review` or `intake-draft` | `{"agent", "kind", "text", "tool", "input"}`, as a run's agent events |

`afm intake draft` prints that the work started; `afm intake status <id> --follow` prints the
stage, then the agents' lines and tools from when it began, until it finishes (exit 0) or fails
(exit 1, with the error). The UI's intake page shows the stage and streams the agents' lines; the
header links every intake at work.

### Go

- `IntakeDraft` gains `Started string`; `IntakeStatus` gains `StartedAt *time.Time` and `Error string`;
  `IntakeDoc` gains `Stage string` and `StartedAt *time.Time`; `Event` gains `IntakeID int64`.
- Constants `IntakeReviewing`, `IntakeDrafting`, `IntakeFailed`, `IntakeFinished` and the event kind
  `EventIntakeStage`, whose body is `IntakeStageEvent { Stage, Error string }`.
- `Backend.IntakeEvents(ctx, id, after int64) ([]Event, error)`: an unknown id wraps `ErrNotFound`.
- `(*Client) WatchIntake(ctx, id, after int64, fn func(Event) error) error`, as `Watch`.

## A planned ticket's repo

`PlannedTicket.Repo` (the `repo` field of a planned ticket on `GET /tickets/{key}`) is the repo
the ticket is built in, owner/name, taken from the ticket's entry in the run's plan. A plan saved
before tickets carried a repo has none, and then it is the run's `Run.Repo`, as before. The type,
field and JSON name are unchanged; for a one-repo run the value is the same.

The backend (`internal/app/app.go`) records each run's repos in the store when it starts the run,
one entry for today's one-repo run: its GitHub repo, local dir, remote, base and worktree root
(`store.SetRunRepos`). No call changes.

## Repo lanes

A run whose approved plan puts tickets in repos other than the run's own `GitHubRepo` builds one
lane per repo (`internal/app/lanes.go`). A lane's options come from the kept project whose
`GitHubRepo` names that repo (its folder, base, remote, worktrees, checks and one-test command),
with the pack's stack recipe for the repo filling its stack; review rounds, check timeout,
builder tools and tracker states stay the run's. A repo no kept project builds refuses the run,
naming its tickets (`ErrRefused`). Two repos whose worktrees would share a root are refused.
`store.SetRunRepos` records every repo, the run's own first.

Each lane has its own sandboxes, review gate, GitHub client, push and commit checks, and
publisher (`scheduler.Lane`); the scheduler routes each ticket through its repo's lane. A ticket
in another repo runs its stack as Compose project `afm<run>-<owner>-<name>-<key>`; the run's own
repo keeps `afm<run>-<key>`. GitHub events, the merge sweep and the QA bounce sweep read each
ticket in its own repo. A one-repo run is unchanged. No call or JSON shape changes.

## Several repos in a run, plan or project

Added in v2, additions only. A run, plan or project with no `OtherRepos` is unchanged; no existing
call, field or JSON name changes.

### Types (internal/api)

- `type RepoOptions struct { GitHubRepo, Repo, Base, Remote, Worktrees string }` (the last three
  `json:",omitempty"`): one more repo besides the run's own `GitHubRepo`. `Repo` is the clone
  folder, absolute. An empty base, remote or worktrees takes the repo's kept project's, else
  `main`, `origin`, and beside the run's own worktrees.
- `RunOptions.OtherRepos []RepoOptions` and `PlanOptions.OtherRepos []RepoOptions`, both
  `json:",omitempty"`.
- `Project.Repos []RepoOptions` (`json:"repos"`): filled on every read (MarshalJSON), the project's
  own repo first, then `Options.OtherRepos`; ignored when sent. A project kept before this has no
  `OtherRepos` and reads back with one repo.
- `func (o RunOptions) AllRepos() []RepoOptions`: the own repo (when named), then `OtherRepos`.
- `func ParseRepoSpec(s string) (RepoOptions, error)`: reads
  `owner/name=dir[,base=b][,remote=r][,worktrees=w]`; an error names the value and what is wrong; no
  file system access. Which CLI flags use it is the cli.commands contract's business.
- `Run.Repos []string` (`json:"repos,omitempty"`): owner/name, the run's own first (from
  `store.RunRepos`).
- `Ticket.Repo` and `TicketLine.Repo string` (`json:"repo,omitempty"`): owner/name the ticket is
  built in; the run's repo when the ticket has none of its own.

### Validation

`RunOptions.Validate` and `Project.Prepare` refuse (400 / `ErrInvalid`, `FieldError` `other_repos`
for projects) an `OtherRepos` entry with no GitHub repo or no folder, or a repo named twice, the
run's own included.

### WithProject

`PlanOptions.WithProject` takes the project's `OtherRepos` when the plan gives none;
`RunOptions.WithProject` takes them like any other option (a run giving `OtherRepos` replaces them).

### Backend (internal/app)

- A plan's tickets may be assigned to any of its repos (`plan.AssignRepos` gets the own repo plus
  `OtherRepos`).
- Lanes: a lane's options are the kept project of that repo when there is one, else the
  run's own (stack cleared, refilled from the pack's recipe); an `OtherRepos` entry then sets the
  lane's folder, and base, remote and worktrees when given. A repo that neither an `OtherRepos`
  entry nor a kept project gives a folder for is refused, as today.
- `checkTicketRepos` accepts a ticket an intake drafted for any of the run's repos.

## Surfaces shown with their repo

In a run holding more than one repo, every surface the API returns is `repo:name`: a ticket's
`leases[].surface` and `claim_wait.surface` on `GET /tickets/{key}`, and a plan's
`surfaces[].name`, `conflict_sets[].surface`, `waits_for_contracts` and `builds_on_base`. The
events behind a ticket's timeline record the surface the same way when they are written: the
`lease_granted` subject, the `surface` of contract change, contract pause and pause acknowledgement
events, and of the DB agent's claim events, so the timeline reads "Lease on repo:name". In a run
of one repo they are the name alone, as before. Types, fields and JSON names are unchanged.

## A planned ticket's waits in plain words

Added, additions only. `PlanTicket.Waits` (a ticket of `GET /runs/{id}/plan`) and
`PlannedTicket.Waits` (the `planned` of `GET /tickets/{key}`), both `json:"waits"` and `[]` when
it waits for nothing, list each thing the ticket waits for as a sentence a person reads: which
ticket, which surface, and the kind in brackets, from `plan.Plan.Waits`.

- A contract: "Waits for the api contract, which ABC-50 writes (a contract)".
- A blocker: "Waits for ABC-50 to merge: it builds on ABC-50's code (a blocker)", or "...: ABC-50
  blocks it in the tracker (a blocker)".
- A conflict set: "Never builds at the same time as ABC-52: they share the surface api (a
  conflict set)".

Producers of an additive surface are no longer put in a conflict set for it, so it makes no such
line. Every other field is unchanged.

## Holds only for design dependencies, parallelism and the run's record

Added, additions only.

- `PlanSurface` (each of a plan's `surfaces`) gains `design` (a contract, interface, schema,
  migration order or behaviour another ticket relies on, the only kind of surface that holds its
  producers apart), `symbols` (the functions, routes or types it names), `shared_append` (every
  path is a file the pack's `[plan] shared_append` names, which holds nobody) and `learned` (what
  an earlier run's record changed about it). Each is left out when empty.
- `ConflictSet` gains `things` (the exact functions, routes or types its tickets all change) and
  `why` (what they change and why each relies on it), left out in plans saved before.
- A conflict set's wait sentence says that why: "Never builds at the same time as ABC-52: ABC-50
  and ABC-52 both change the design of api, and each relies on it as the other leaves it, so they
  never build at once (a conflict set)". A plan saved before keeps the older sentence.
- `PlanView` (`GET /runs/{id}/plan`) gains `parallelism`: `{"tickets", "chain", "peak",
  "builders"}`, the plan's tickets, its longest chain of holds and blockers in order, and the
  expected peak of builders running under the run's builder cap. Left out while a plan is made.
- `Report` (`GET /runs/{id}/report`) gains `pairs`, `[]` when none: each pair the plan held apart
  (`held`, `hold` of `conflict set` or `contract`, `surface`, `overlapped` and the common `files`),
  and each pair built together that changed a common file (`conflicted`, `conflicts`, and
  `resolved`: `resolved`, `shared-append` or `held for the operator`). The report's text and
  Markdown list both.

Every other field is unchanged.

## Judged ticket requests, red main re-runs, surface accuracy and stall labels

Added, additions only.

- `GET /repos/{owner}/{name}/surface-accuracy` returns `{"repo", "claims", "touched", "accuracy",
  "records"}`: the surfaces merged tickets of the repo were planned to produce (`claims`), those
  their pull requests changed a file in (`touched`), `touched` over `claims` (0 with no claim), and
  each merge's record (`run`, `ticket`, `pr`, `claimed`, `touched`, `untouched`, `unmapped`),
  newest run first. `records` is `[]` when none. A server that keeps no record answers 404.
- A ticket's timeline gains the architect's step on a ticket request: "Ticket request applied
  without a person" or "Ticket request put to a person", kind `planned`, with its reason.
- A ticket's timeline gains afm's own re-run of a red base, kind `ci_rerun`, titled "afm's re-run
  of <base>": that it re-ran, that the re-run passed, or that it failed again and a person was asked.
- `Ticket` (`GET /tickets/{key}`) gains `stall_class` (`setup` or `code`), `stall_cause`,
  `stall_fix` and `stall_owner`, from its newest stall; left out with no stall. A held ticket's
  tracker comment says the same.
- `POST /tickets/{key}/setup-fixed?run=&by=` marks a held ticket's setup stall fixed and resumes it,
  answering a `ResumeResult`. A ticket whose newest stall is not setup, or that still waits on
  something else, is refused with 409. afm also resumes a held setup stall by itself once its pull
  request's checks pass again, only when that stall was CI staying red and the ticket is held on it
  still: no operator's hold, resume, wait or open decision since.

Every other field is unchanged.

## One contract-wait rule for start, inbox, Home and merge

Added, additions only.

- A pull request otherwise ready to merge whose merge order has it wait for another ticket to merge
  first, as `afm merge` would refuse it, is no longer an inbox item of kind `merge`: it is kind
  `ci`, as the merge line's order waits are, with a `reason` reading "waits for ABC-79 to merge
  first: ABC-79 produces api.operator-feed and has not merged (no pull request yet)". The feed's
  `merging` lists it with `waits` `order`, and Home's needs no longer list it. No new kind.
- `MergePR` (`GET /tickets/{key}/merge` and `GET /epics/{epic}/merges`) is `ready: false`
  for such a pull request, with that wait first in `waits` and `ahead_of_order: true`.
- A run event `contract_over_claim` on a ticket whose pull request changed none of the paths of a
  surface its plan said it consumes, body `{"surface", "producer", "files"}`, written once per
  surface and writer. Its merge is not held for that writer.
- `PairOutcome` in `Report.pairs` gains `over_claim` and `consumer`: a contract hold whose consumer
  changed none of the surface's paths, counted whether or not the writer built a pull request.
- A plan's ticket gains `joined`, numbering from 1 the tickets that joined the run after approval;
  tickets planned before one wait on none of its contracts.
