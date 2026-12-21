# Contract: store.api

Package `internal/store`: afm's run state in one SQLite file, through `database/sql`.
Files: store.go, query.go, tickets.go, runs.go, plans.go, contracts.go, handshake.go,
planleases.go, surfaces.go, changes.go, resumes.go.

Every method takes `ctx context.Context` first and wraps its errors with what it was doing.
A lookup miss wraps `ErrNotFound`, never `(zero, nil)`. Times are stored in UTC.

## Opening

- `Open(ctx, path string) (*Store, error)`: opens or creates the file and migrates it.
- `(*Store) Close() error`

## Errors

| Error | Meaning |
| --- | --- |
| `ErrNotFound` | the run, ticket, plan, contract, lease or surface does not exist |
| `ErrStaleFreeze` | a freeze asked for a version older than the frozen one, or its `from` is no longer frozen |
| `ErrContractRefused` | a freeze asked for a version the architect refused |
| `ErrLeaseHeld` | a one-holder surface is held by another ticket, so a plan grant must wait |
| `ErrMigrationTaken` | another ticket in the run already has the migration id |

## Runs

`Run{ID, Epic, StartedBy, State, StartedAt, Version, Repo}`

- `CreateRun(ctx, Run) (Run, error)`: stamps StartedAt, fills ID.
- `GetRun(ctx, id) (Run, error)`
- `SetRunState(ctx, id, state) error`
- `LatestRun(ctx) (Run, error)`
- `ListRuns(ctx, state) ([]Run, error)`: every run in that state, oldest first; empty, not an
  error, when there are none.
- `InterruptRun(ctx, id, reason) ([]string, error)`: for a run left `running` by an afm that
  ended without saying (a crash). In one transaction it saves each of the run's tickets in
  `TicketBuilding` as `TicketInterrupted`, releases every granted lease of the run with reason,
  and sets the run to `RunStopped`. Returns the keys of the tickets it interrupted, sorted.
  `ErrNotFound` when the run does not exist or is not `RunRunning`, so a run that ended
  meanwhile is left alone.

Run states: `RunPlanned` (`planned`), `RunRunning` (`running`), `RunStopped` (`stopped`),
`RunFinished` (`finished`).

- `Lock(path, owner) (unlock func() error, error)`: takes the lock on the store at path, held in
  `path + ".lock"`, for one process at a time, and writes owner into it. `ErrLocked`, naming the
  holder, when another process holds it. The operating system frees the lock when its holder
  ends, crash or not. `afm serve` takes it before opening the store.

## Tickets

`Ticket{RunID, Key, State, Branch, PR, Attempts, StartedAt, PROpenedAt, RetriedAt, UpdatedAt}`.
State is the scheduler's name for it (`building`, `review`, `done`, `stalled`, `held`,
`interrupted`, `closed`). The store names the two it reads itself: `TicketBuilding`
(`building`) and `TicketInterrupted` (`interrupted`). The scheduler's `StateBuilding` and
`StateInterrupted` are these constants, and the store's queries pass them as parameters
rather than spelling them in SQL.

- `SaveTicket(ctx, Ticket) error`: insert or replace, keeping StartedAt, PROpenedAt and
  RetriedAt.
- `GetTicket(ctx, runID, key) (Ticket, error)`
- `ListTickets(ctx, runID) ([]Ticket, error)`

`RetriedAt` (new) is when a stalled ticket was given a new builder in that run,
zero if never. Only `MarkTicketRetried` sets it; `SaveTicket` ignores the field and keeps the
stored value.

- `MarkTicketRetried(ctx, runID, key) error`: stamps RetriedAt on the run's ticket.
  `ErrNotFound` when the run has no such ticket. Marking again keeps the first time.
- `TicketRetried(ctx, runID, key) (bool, error)`: whether the ticket was retried in this run or
  in any other run of the same repo (`Run.Repo`), so the once-per-ticket retry limit holds across
  runs. False, not an error, for a ticket never saved. `ErrNotFound` when the run does not exist.

## Resumes

In resumes.go (new). A person's request to put a held or stalled ticket back in the queue, with
a note for its builder, kept until a later run of the same repo starts the ticket.

`Resume{ID, RunID, TicketKey, By, Note, Reason, Waits, Session, Ref, CreatedAt, TakenBy, TakenAt}`.
RunID is the run the ticket was held in; By who asked; Note their note (may be empty); Reason
why afm held it; Waits what it waited for when resumed anyway (empty when nothing); Session the
builder session to resume (empty when none was recorded); Ref the recovery ref its work is in
(empty when none). TakenBy is the run that started it, 0 until one does; TakenAt when.

- `RequestResume(ctx, Resume) (Resume, error)`: stores it, stamps CreatedAt, fills ID; TakenBy
  and TakenAt are ignored. The run must exist (an unknown run is an error); an empty TicketKey
  or By is an error.
- `TakeResume(ctx, runID, key) (Resume, error)`: in one transaction, finds the newest resume of
  key not yet taken, in any run of the same repo as runID (`Run.Repo`), marks it and every
  older untaken one of key in that repo taken by runID, and returns the newest as taken.
  `ErrNotFound` when there is none, or the run does not exist. Taking again finds nothing.

### QA bounces

A ticket afm built that a tester moves to the pack's QA failed status goes back in the queue as a
resume, so the next run takes it as it takes a person's resume. Two fields are added, both 0 for a
person's resume of a held ticket:

`Resume{..., Round, PR}`. Round is which QA bounce of the ticket this is, 1 for the first; PR the
merged pull request the tester sent back. For a bounce, RunID is the run the ticket was done in,
By who sent it back (the comments' authors, or the tracker's word for a tester), Note the tester's
comments since afm moved it to done (empty when none), Session the builder session to resume
(empty when none was recorded) and Ref empty.

- `RequestResume` stores Round and PR as given; a negative Round or PR is an error.
- `TakeResume` returns them.
- `ListResumes(ctx, key) ([]Resume, error)` (new): every resume of key, in any run, oldest first,
  taken or not; empty, not an error, when there are none. The sweep reads it to skip a done ticket
  already bounced from that run and to number the next bounce.

Migration: `resumes` gains `round INTEGER NOT NULL DEFAULT 0` and `pr INTEGER NOT NULL DEFAULT 0`,
as a new migration at the end.

## Plans

`Plan{RunID, Body, CreatedAt, ApprovedBy, ApprovedAt}`, `(Plan) Approved() bool`

- `SavePlan(ctx, runID, body) error`
- `ApprovePlan(ctx, runID, by) error`
- `GetPlan(ctx, runID) (Plan, error)`
- `LatestPlannedRun(ctx, epic, repo) (Run, error)`: newest run of the epic in the repo still
  `RunPlanned`; the run afm plan --approve and afm run act on.
- `LatestShownRun(ctx, epic, repo) (Run, error)`: newest run of the epic in the repo that is
  `RunPlanned` or `RunRunning`; the run afm plan --show prints, so a plan being built is shown
  too. `ErrNotFound` when there is none.

`LatestPlan` is removed: it had no callers.

## Surfaces and leases

`Surface{RunID, Name, Paths []string, Contract, Owner, Additive}`

`Lease{ID, RunID, Surface, TicketKey, State, Reason, CreatedAt, UpdatedAt}`, with State one of
`LeaseRequested`, `LeaseGranted`, `LeaseRefused`, `LeaseReleased`.

- `SaveSurface(ctx, Surface) error`: insert or replace; the run must exist.
- `ListSurfaces(ctx, runID) ([]Surface, error)`
- `RequestLease(ctx, Lease) (Lease, error)`: stored as requested, ID filled in.
- `SetLeaseState(ctx, runID, id, state, reason) error`
- `ListLeases(ctx, runID) ([]Lease, error)`
- `TouchLease(ctx, runID, id) error`: records an edit under the lease (sets UpdatedAt).
- `ReleaseTicketLeases(ctx, runID, ticket, reason) (int, error)`: releases every granted lease
  of the ticket, returns how many.
- `ExpireIdleLeases(ctx, runID, idleSince time.Time) ([]Lease, error)`: releases the run's granted
  leases with no grant or edit since idleSince and returns them as they were before. **A lease
  whose ticket is saved in the run with state `building` never expires**, however long it is
  idle: a builder can change files from the shell, which no hook sees, so idleness proves
  nothing while it builds. Its leases end through `ReleaseTicketLeases` when it leaves building.
  Tickets in any other state, or not saved at all, expire as before.
- `GrantProducedLeases(ctx, runID, ticket) ([]Lease, error)`: grants the ticket a lease on every
  surface the plan says it produces, in one transaction; `ErrLeaseHeld` when another ticket holds
  a one-holder surface. Writes `EventLeaseGranted` with reason `PlanGrantReason`.

`Migration{RunID, ID, TicketKey, LeaseID, CreatedAt}` is a migration id the DB agent gave a ticket.

- `GrantMigration(ctx, runID, leaseID, migration, reason) error`: grants a requested lease and
  stores its migration id in one transaction. An id another ticket in the run has wraps
  `ErrMigrationTaken` and grants nothing; an empty id, or a lease not `requested`, is an error; a
  lease the run does not have wraps `ErrNotFound`.
- `ListMigrations(ctx, runID) ([]Migration, error)`: oldest first.

## Plan graph and pauses

`TicketSurface{RunID, TicketKey, Surface, Relation}`, Relation `RelProduces` or `RelConsumes`.

- `LinkTicketSurface(ctx, TicketSurface) error`: idempotent.
- `ConsumersOf(ctx, runID, surface) ([]string, error)`
- `UnfrozenConsumed(ctx, runID, ticket) ([]string, error)`: consumed surfaces some other ticket
  produces that have no frozen contract.

`Pause{RunID, MessageID, TicketKey, Surface, FromVersion, ToVersion, Body}`

- `SendPause(ctx, Pause, Message) (Pause, error)`: message and pause together; the message must be
  blocking.
- `OpenPauses(ctx, runID, ticket) ([]Pause, error)`: pauses whose message is unacknowledged.

## Contracts

`ContractVersion{RunID, Surface, Version, Author, Body, CreatedAt, FrozenAt, RefusedAt, RefusedReason}`,
`PauseSend{Pause, Message}`

- `ProposeContract(ctx, runID, surface, author, body) (ContractVersion, error)`
- `FreezeContract(ctx, runID, surface, version) error`
- `FreezeContractPausing(ctx, runID, surface, version, from int, pauses []PauseSend) ([]string, error)`:
  one transaction; returns the tickets it paused. A pause whose ticket already has one for this
  surface and version is skipped, so freezing again never pauses a consumer twice. When version
  is already frozen it only sends the missing pauses: this repairs a store left by older code
  with the version frozen but some consumers not paused. `ErrStaleFreeze` when neither from nor
  version is frozen, or from is not older than version.
- `PreviousFrozen(ctx, runID, surface, version) (ContractVersion, error)`: the newest version
  older than version that was ever frozen; `ErrNotFound` when none was.
- `FrozenContract(ctx, runID, surface) (ContractVersion, error)`
- `ListContractVersions(ctx, runID, surface) ([]ContractVersion, error)`
- `RepoFrozenContracts(ctx, repo) ([]ContractVersion, error)`
- `FrozenFromOtherRepos(ctx, runID, ticket) ([]ContractVersion, error)`: the frozen versions of
  the contracts a ticket consumes on another repo's surfaces, by surface. A consumer's brief
  carries their text, as their files are in the producer's repo.

## Contract change requests

In changes.go. `ContractChange{ID, RunID, Surface, TicketKey, Agent, FromVersion, Change, Reason,
State, Decision, ToVersion, CreatedAt, DecidedAt}`, states `ChangeRequested`, `ChangeAccepted`,
`ChangeRefused`. `RequestContractChange`, `ContractChangeByID`, `PendingContractChanges` and
`DecideContractChange` are unchanged (see hub-coordination.md).

- `AcceptContractChange(ctx, runID, id int64, author, body, decision string, pauses func(from, cur ContractVersion) []PauseSend) (ContractChange, []string, error)`
  (new): accepts a requested change in **one transaction**. It stores body as the surface's
  next version (by author), freezes it over the request's FromVersion, sends the pauses that
  `pauses` builds from the old and new versions (skipping a ticket already paused for that
  version, as `FreezeContractPausing`), and marks the request accepted with decision and the new
  version. Returns the request as decided and the tickets it paused, in the order `pauses` gave
  them. `pauses` is called inside the transaction and must not use the store.
  Errors, each leaving nothing written, so the request stays `requested` and decidable:
  `ErrNotFound` for no such request; an error when it is not `requested`; `ErrStaleFreeze` when
  FromVersion is no longer the frozen version; any write that fails.

## Turn usage

What each agent turn cost, as the runtime reported it (for the Claude CLI, the stream-json result
event's `usage` and `total_cost_usd`). In runs.go.

`Tokens{Input, CacheWrite, CacheRead, Output int64, CostUSD float64}`, with
`(Tokens) Add(Tokens) Tokens` (field by field) and `(Tokens) IsZero() bool`.

`TurnUsage{ID, RunID, Role, Agent, Ticket, Tokens, CreatedAt}`. Ticket is empty for a turn not on
one ticket, such as the architect's; Agent may be empty for an agent with no hub name (QA, reviewer).

`UsageTotal{Ticket, Role string, Turns int, Tokens}`

- `RecordTurnUsage(ctx, TurnUsage) (TurnUsage, error)`: stores one turn, stamps CreatedAt, fills
  ID. The run must exist: an unknown run is an error (the foreign key), not a silent insert.
- `UsageTotals(ctx, runID) ([]UsageTotal, error)`: the run's turns summed by ticket and role,
  sorted by ticket then role (the empty ticket first). Empty, not an error, when the run has no
  recorded turns.

## Schema change

Migration 23 adds `resumes`: `id INTEGER PRIMARY KEY`, `run_id` (references `runs`),
`ticket_key`, `requested_by`, `note`, `reason`, `waits`, `session_id`, `ref`, `created_at`,
`taken_by INTEGER NOT NULL DEFAULT 0`, `taken_at TEXT NOT NULL DEFAULT ''`, with an index on
`(ticket_key, taken_by)`. No existing table changes.

Migration 16 adds `migration_ids`: `run_id` (references `runs`), `migration`, `ticket_key`,
`lease_id` (references `leases`), `created_at`, keyed by `(run_id, migration)` so one id goes to one
ticket in a run. No existing table changes.

Migration 15 adds `tickets.retried_at TEXT NOT NULL DEFAULT ''`. Existing rows stay empty: no
earlier run recorded a retry.

Migration 13 adds `turn_usage`: `id INTEGER PRIMARY KEY`, `run_id` (references `runs`), `role`,
`agent`, `ticket_key`, `input_tokens`, `cache_write_tokens`, `cache_read_tokens`,
`output_tokens` (INTEGER), `cost_usd` (REAL), `created_at`, with an index on
`(run_id, ticket_key, role)`. No existing table changes.

Earlier: `ListRuns`, `InterruptRun` and `LatestShownRun` use existing columns.
`ExpireIdleLeases` reads the existing `tickets` table; `PreviousFrozen` reads
`contract_versions.frozen_at` and the pause skip reads `contract_pauses`.

## Cross-repo runs

A run holds a set of repos, and each of its tickets is built in one of them. A run with one repo
behaves exactly as before.

### Run repos

In runs.go. `RunRepo{Repo, Dir, Remote, Base, Worktrees string}`: Repo the GitHub repository,
owner/name; Dir the local clone; Remote the git remote (such as `origin`); Base the branch built
on; Worktrees the root its worktrees go under. `Run` is unchanged and stays comparable: `Run.Repo`
is the run's first (or only) repo.

- `SetRunRepos(ctx, runID, []RunRepo) error`: replaces the run's repos with the list, in order, in
  one transaction. An empty list, an entry with an empty Repo, or two entries with the same Repo
  (compared case-insensitively) is an error and writes nothing. `ErrNotFound` when the run does
  not exist.
- `RunRepos(ctx, runID) ([]RunRepo, error)`: the run's repos in the order set. A run whose repos
  were never set (every run stored before this) reads back as one entry, `{Repo: Run.Repo, Base:
  Run.Base}`, or an empty list when `Run.Repo` is empty. `ErrNotFound` when the run does not
  exist.

### A ticket's repo

`Ticket` gains `Repo string`, the owner/name repo the ticket is built in.

- `SaveTicket` stores Repo. An empty Repo on a new row stores the run's `Run.Repo`; an empty Repo
  on a row that exists keeps the stored repo, so a save that does not name it never moves it.
- `GetTicket`, `ListTickets` return it.

"The ticket's repo in a run" below is its saved row's repo, or the run's `Run.Repo` when the run
has no row for it. "The repos a run holds" is its `RunRepos` together with its `Run.Repo`.

### Cross-run matching

Each lookup that matched earlier runs on `runs.repo` now matches on the ticket's repo:

- `TicketRetried(ctx, runID, key)`: true when key was retried in any run where its repo is the
  ticket's repo in runID.
- `TakeResume(ctx, runID, key)`: takes the resumes of key whose ticket's repo in their run is the
  ticket's repo in runID.
- Lease carry in `GrantProducedLeases` (carry.go): the earlier run a lease is carried from is the latest that left key
  held or stalled with the same ticket repo as in runID.
- `RepoOpenPersonDecisions(ctx, runID)`, `RepoUnappliedPersonDecisions(ctx, runID)`: a decision
  matches when one of its tickets' repo in the decision's run is a repo runID holds; a decision
  naming no ticket of its run matches on its run's `Run.Repo`.
- `LatestPlannedRun(ctx, epic, repo)`, `LatestShownRun(ctx, epic, repo)`, `LaterPlan(ctx, r)`:
  match a run that holds repo (`LaterPlan`: that holds `r.Repo`).

Signatures and errors of these are unchanged. For a one-repo run every ticket's repo is the
run's, so each returns what it returned before.

### Schema change

Migration 39 adds `run_repos`: `run_id` (references `runs`), `seq INTEGER`, `repo`, `dir`,
`remote`, `base`, `worktrees` (TEXT), keyed by `(run_id, seq)` with an index on `repo`; and
`tickets.repo TEXT NOT NULL DEFAULT ''`, set for every existing row to its run's `runs.repo`.
No existing run gains `run_repos` rows, so it reads back unchanged.

## Surfaces are a repo's

A surface belongs to one repo, so its identity in a run is (repo, name): two repos may each have a
`migrations` surface. A run with one repo behaves exactly as before.

### References

Every call that takes a surface by string (`ProposeContract`, `FreezeContract`,
`FreezeContractPausing`, `PreviousFrozen`, `FrozenContract`, `ListContractVersions`,
`RefuseContract`, `ConsumersOf`, `ProducersOf`) takes a reference: `repo:name`, or the name alone
when only one of the run's repos has a surface of that name. A name more than one repo has is
refused, naming the repos. A name no repo has resolves to the run's `Run.Repo`, so it fails as
before (`ErrNotFound`, or refused by the schema).

- `SurfaceRef(repo, name string) string`: `repo:name`, or `name` when repo is empty.
- `ShowSurface(multi bool, repo, name string) string` and `(*Store) ShowSurface(ctx, runID, repo,
  name)`: how a surface is shown, `repo:name` when the run holds more than one repo, else the name.
- `(*Store) MultiRepo(ctx, runID) (bool, error)`: the run holds more than one repo.
- `(*Store) TicketRepo(ctx, runID, key) (string, error)`: the ticket's repo in a run, as defined
  under Cross-repo runs.
- `(*Store) SurfaceRepo(ctx, runID, ref) (string, error)`: the repo a reference resolves to, as
  the calls above resolve it.

### Records

`Surface`, `Lease`, `LeaseWait`, `ContractVersion`, `TicketSurface`, `Pause`, `Migration` and
`ContractChange` gain `Repo string`, the surface's repo. Name fields keep the name alone.

- `SaveSurface`: an empty Repo is the run's `Run.Repo`. `ListSurfaces` orders by name, then repo.
- `RequestLease`: a lease is always on its ticket's repo's surface. `Surface` is a name or a
  reference in that repo; a `Repo`, or a reference, naming another repo is an error.
- `LinkTicketSurface`, `RequestContractChange`: with no Repo, a name alone is the ticket's repo's
  surface when it has one, else the one repo's that has it (a web ticket consuming the backend's
  API).
- `GrantMigration`: migration ids are unique per (run, repo), so each repo may give out `0042`.
- `GrantProducedLeases`, `GrantWaitingLease` and the lease carry: holders are counted per (repo,
  surface). A carried lease goes to the ticket's repo's surface of the same name.
- `UnfrozenConsumed` returns surfaces as the run shows them (`ShowSurface`), which are references.
- `RepoFrozenContracts(repo)` matches on the contract's repo.

### Schema change

Migration 42 (after 40, held for it, and 41, both shipped in v0.1.42) rebuilds `surfaces`, `leases`, `contracts`, `contract_versions`, `ticket_surfaces`,
`contract_pauses` and `migration_ids` with a `repo TEXT NOT NULL` column in their keys and foreign
keys: surfaces `(run_id, repo, name)`, contracts `(run_id, repo, surface)`, contract versions
`(run_id, repo, surface, version)`, ticket surfaces `(run_id, ticket_key, repo, surface,
relation)`, migration ids `(run_id, repo, migration)`; leases and pauses reference `(run_id, repo,
surface)`. Every existing row takes its run's `runs.repo`; lease ids are kept, so migration ids and
carried leases still point at them. `contract_changes` gains `repo TEXT NOT NULL DEFAULT ''`, set
the same way.
