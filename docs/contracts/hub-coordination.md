# Contract: hub.coordination

Package `internal/hub` (and `internal/claudecli/hub.go`, which starts it): the coordination
tools agents call over MCP, the hooks that hold them, and the events both write. The conductor
starts one server per agent with an `Identity{RunID, Role, Agent, Ticket}`; the agent never names
itself. Every call is written as a `tool_call` event (`CallRecord`), outcome `ok`, `error` or
`refused`. A role calling a tool it may not call is refused, not run.

## Tools

| Tool | Roles | Arguments | Result |
| --- | --- | --- | --- |
| `send` | all | to, body, kind (info, question, blocking) | `{id, to, kind}` |
| `inbox` | all | none | messages, oldest first |
| `ack` | all | message, note | `{acked}` |
| `report` | all | status (done, blocked), summary | `{queued}` |
| `claim` | builder, db | surface, reason | `{request, surface, state}` |
| `release` | builder, db | surface | `{request, surface, state}` |
| `contract_get` | all | surface | `{surface, version, author, text, frozen_at}` |
| `contract_propose` | builder | surface, text | `{surface, version}` |
| `contract_change` | builder | surface, change, reason | `{request, surface, from_version, state}` |
| `contract_freeze` | architect | surface, version | `{surface, version, paused}` |
| `contract_refuse` | architect | surface, version, reason | `{surface, version, refused}` |
| `contract_change_decide` | architect | request, accept, reason, text | `{request, state, to_version, paused}` |
| `grant` | architect, db | request, yes, reason, migration | `{request, surface, state, migration}` |
| `decide` | architect | question, answer, reason, tickets | `{id}` |
| `task_create`, `task_update`, `task_list` | all | as today | as today |
| `ask_human` | architect | question, owner | `{queued}` |
| `ask_person` | architect, db | question, tickets, hold, options, recommended, reason, kind, actions | `{decision, state}` |
| `ticket_request` | architect, builder | summary, description, criteria, blocks, blocked_by | `{queued}` |

### Contracts across repos

A contract is owned by its surface's repo, where its file lives. `contract_propose` from a builder
whose ticket is built in another repo is refused, naming the surface's repo; it may still read the
contract with `contract_get`. Freezing a new version over a frozen one pauses every consumer of
the surface, whatever repo it is built in. A consumer in another repo starts once the contract is
frozen, not once its producer merges, and its brief carries the frozen text.

### ask_person (new)

The architect or the DB agent puts a decision it must not make to a person. `tickets` are the
tickets it affects; `hold`, a subset of them, wait for the answer; `options` are 2 to 4;
`recommended` numbers one of them from 1, and `reason` says why. `kind`, optional, says who decides
it: `product` (requirements, scope, behaviour; the default, and the one to use when unsure),
`ticket-request` or `operator` (the build host, tooling, afm itself). `actions`, optional, are the
tracker changes an option makes, each `{option, from, criteria, to, title, description}`: `criteria`
moved word for word off the held ticket `from` onto the affected ticket `to`, or onto a new ticket
titled `title`; with no `from`, `criteria` are the new ticket's own. The decision is stored open
(`store.PersonDecision`) and a `decision_filed` event is written under `decision-<id>`.

Errors: no question or reason; no tickets; fewer than 2 or more than 4 options, or an empty one;
`recommended` out of range; a held ticket it does not affect; a kind not listed above; an action
whose option is out of range, with no criteria or an empty one, with both or neither of `title`
and `to`, with `to` but no `from`, naming a ticket the decision does not affect, or moving criteria
off a ticket it does not hold.

Once an option with actions is chosen, the run applies them in the tracker before the architect
applies the rest of the answer and before any held ticket resumes: it files the new ticket (once,
however often it is tried), adds the criteria to `to`, takes them off `from`, and reads each ticket
back. Each held ticket's builder is told its criteria as they now read, and QA judges those. If a
step fails, the decision is open again with the error (`apply_error`), shown in the inbox, and its
tickets stay held until a person answers it again.

While it is open, a run of the same repo does not start a held ticket: the ticket waits as
`waits for decision <id>: <question> (afm decide <id> <option>)`, and is held with that reason when
the run ends. Every decision goes to the operator's inbox. On each poll tick, when it names the
requirement it would change (`requirement_document`, `requirement_version`, `requirement_clause`)
and sets `only_product_owner`, or its kind is one the pack's `[decisions] in_tracker` lists (none by
default; `afm decide ask <id>` files any decision on request), and it has a one-line question
(`title`, at most 80 characters ending with `?`, or a `question` that short), the run files it in
the tracker as a `Q:` question ticket titled `Q: <title>`, the question in full in its description (blocking
the first held ticket, else the first affected one; blocking the other held ones; related to the
rest) and reads that ticket's comments. The first answer stands, given in afm
(`POST /decisions/{id}/answer`, `afm decide`) or as a tracker comment starting `Answer:` that names
an option by number or text; a second is refused. `afm serve`'s sweep reads tracker answers too, so
one given after the run ended counts. An answer writes `decision_answered` (with `by` and `via`),
sends the asker a message, and records a `person` decision with the architect's decisions.

### contract_change (new)

A builder asks to change a frozen contract its ticket consumes or produces. `change` says what
should change, `reason` why. The request is stored with the frozen version it was made against
(`from_version`) in state `requested`, and waits for the architect.

Errors: the agent has no ticket; `surface`, `change` or `reason` empty; the surface has no frozen
contract (wraps `store.ErrNotFound`); the ticket neither consumes nor produces the surface.

A producer that wants to publish its own v2 may still call `contract_propose`; `contract_change`
is how anyone asks first, with a reason.

### contract_change_decide (new)

The architect decides one `requested` change request.

- `accept` false: refused. `reason` is required and is the alternative the asker should take.
- `accept` true: `text` is required and is the whole v2 contract. The hub stores it as the next
  version (author `architect`), freezes it and pauses every consumer of the surface with the
  v1-to-v2 difference. `to_version` and `paused` report the result. Storing the version, the
  freeze, the pauses and marking the request accepted are **one transaction**
  (`store.AcceptContractChange`): a failure part-way writes none of them, so the request stays
  `requested` and can be decided again. The `contract_change_accepted` event is written before
  the `contract_paused` events, so an asker that also consumes the surface ends `paused`.
- A **stale** request, one whose `from_version` is no longer the frozen version, cannot be
  accepted: accepting it refuses it instead, with the reason "the request was made against vN,
  but vM is frozen now; read vM and ask again if the change is still needed". The result is
  `state: refused`, not an error, and a `contract_change_refused` event carries the reason. It is
  never re-based on the new version: the asker decides whether the change still applies.

Errors: `request` not positive; the request does not exist (wraps `store.ErrNotFound`); it is not
`requested`; a required argument is empty; a store write fails (nothing is written).

### ack (changed)

Unchanged arguments and result. When the message lifts one of the agent's ticket's contract
pauses, it also writes a `contract_pause_acked` event about the ticket.

### contract_freeze (changed)

Unchanged arguments and result. It now also writes one `contract_paused` event per ticket it
pauses.

### grant (changed)

A grant (`yes` true) on a surface whose owner is `db` needs `migration`, the migration id or
timestamp the DB agent gives the ticket. The lease is granted and the id stored in one transaction
(`store.GrantMigration`); an id another ticket in the run already has is an error naming that
ticket (wraps `store.ErrMigrationTaken`) and grants nothing, so the DB agent picks the next one.
The result carries `migration`. Grants on other surfaces and refusals are unchanged.

## The DB agent

`plan.DB` (`plan.NewDB(runner, store, DBConfig{RunID, Dir, Args})`) runs fresh turns as role and
agent `db`, one at a time.

- `DecideClaim(ctx, Claim) (Ruling, error)`: the scheduler sends it every claim on a surface whose
  owner is `db`; the architect gets the rest. The prompt lists the migration ids the run already
  gave out. The turn calls `grant`; a turn that decides nothing is tried once more, told why its
  grant call failed (read from the hub's `tool_call` event); then the conductor refuses the claim.
  The builder is told by message, with its migration id when granted. `Ruling.Migration` is the id.
- `ReviewChange(ctx, SchemaChange{Ticket, Files, Diff}) (Ruling, error)`: before every push, the
  scheduler reads what the branch changes inside DB-owned surfaces (`pushcheck.Checker.SchemaChange`)
  and, when anything, asks the DB agent. The reply is `{"approve": bool, "reason": "..."}`;
  `Decision` is `approved` or `refused`. A refusal sends the ticket back to its builder with the
  reason and through the review gate again, at most `dbRounds` (2) times, then the ticket stalls.
  A review with no usable reply in two turns is refused by the conductor (`ByConductor`) and the
  ticket stalls at once.

With no surface owned by `db` in the plan, neither is ever called, so no DB agent turn starts.

## Events

Each is a `store.Event` whose subject is a ticket key and whose body is JSON.

DB agent events, in `internal/plan`, body `{surface, request, migration, files, reason,
by_conductor}` (each when set). `plan.DBEventKinds` lists them, and `plan.DBState(evs) (state,
reason, migration)` reads them; `GET /tickets/{key}` returns them as `db`, `db_reason` and
`migration`.

| Kind | State after |
| --- | --- |
| `db_claim_asked` | `deciding` |
| `db_claim_granted` | `granted` |
| `db_claim_refused` | `refused` |
| `db_review_asked` | `reviewing` |
| `db_review_approved` | `approved` |
| `db_review_refused` | `change_refused` |

Contract change events:

| Kind | Subject | Body | Written by |
| --- | --- | --- | --- |
| `contract_change_requested` | asker's ticket | `{request, surface, from_version, change, reason, agent}` | `contract_change` |
| `contract_change_refused` | asker's ticket | `{request, surface, from_version, reason, by_conductor}` | `contract_change_decide`, or the conductor |
| `contract_change_accepted` | asker's ticket | `{request, surface, from_version, to_version, reason, paused}` | `contract_change_decide` |
| `contract_paused` | paused ticket | `{surface, from_version, to_version}` | any freeze that pauses |
| `contract_pause_acked` | acknowledging ticket | `{message, surface, to_version, open}`, open being its pauses still unacknowledged | `ack` |
| `contract_change_rebuild` | ticket with an open pull request | `{pr, surfaces, to_versions}` | the conductor (scheduler) |
| `contract_change_rebuilt` | rebuilt ticket | `{pr}` | the conductor, once the rebuild pushed the pull request again |
| `contract_change_rebuild_stopped` | rebuilt ticket | `{pr, reason}` | the conductor, when the rebuild stalled or was interrupted |

Existing kinds are unchanged: `tool_call`, `report`, `ask_human`, `ticket_request`,
`edit_blocked`, `delivered`, `stop_blocked`, `stop_allowed`, `stop_gave_up`, `paused`.

Exported names: `EventContractChangeRequested`, `EventContractChangeRefused`,
`EventContractChangeAccepted`, `EventContractPaused`, `EventContractPauseAcked`,
`EventContractChangeRebuild`, `EventContractChangeRebuilt`, `EventContractChangeRebuildStopped` in
`internal/hub`; the three rebuild names are also in `internal/scheduler`.
`hub.ContractChangeEventKinds` lists the eight, and `hub.ContractChangeState(evs []store.Event)
string` reads a ticket's events, oldest first, and returns its current state, empty when there are
none. `GET /tickets/{key}` returns it as `contract_change`.

| State | After |
| --- | --- |
| `requested` | `contract_change_requested` |
| `refused` | `contract_change_refused` |
| `accepted` | `contract_change_accepted` |
| `paused` | `contract_paused` |
| `adapted` | `contract_pause_acked` with `open` 0 while `paused`; one with pauses still open, or during a rebuild, changes nothing |
| `rebuilding` | `contract_change_rebuild` |
| `rebuilt` | `contract_change_rebuilt` |
| `rebuild_stopped` | `contract_change_rebuild_stopped` |

## Store records it relies on

`store.ContractChange{ID, RunID, Surface, TicketKey, Agent, FromVersion, Change, Reason, State,
Decision, ToVersion, CreatedAt, DecidedAt}`, states `requested`, `accepted`, `refused`.

- `RequestContractChange(ctx, ContractChange) (ContractChange, error)`
- `ContractChangeByID(ctx, runID, id) (ContractChange, error)`: `ErrNotFound` on a miss.
- `PendingContractChanges(ctx, runID) ([]ContractChange, error)`: `requested`, oldest first.
- `DecideContractChange(ctx, runID, id, state, decision string, toVersion int) error`: only from
  `requested`; anything else is an error.
- `AcceptContractChange(ctx, runID, id, author, body, decision, pauses) (ContractChange, []string, error)`:
  the one-transaction accept; see store-api.md.

## Hooks

Unchanged: `pre-tool-use` holds a paused consumer at any non-hub tool and guards edits by lease,
`post-tool-use` delivers messages, `stop` holds an agent with an open blocking message at most
`MaxStopBlocks` times. `internal/claudecli/hub.go` is unchanged.
