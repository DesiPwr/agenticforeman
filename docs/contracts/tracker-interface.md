# Contract: tracker interface

Package `internal/tracker` (`tracker.go`): the contract every ticket tracker afm uses meets, and
the rules they share. Adapters: `tracker/githubtracker` (a repository's GitHub issues, the default
with no pack, see `docs/contracts/github-tracker.md`), `linear` (Linear), `tracker/filetracker` (a
directory of Markdown files), `tracker/commandtracker` (a program the operator names).

## Tracker

Unchanged by this version.

```go
type Tracker interface {
	ListReady(ctx context.Context, q Query) (ReadySet, error)
	Get(ctx context.Context, key string) (Ticket, error)
	Comment(ctx context.Context, key, body string) error
	MoveTo(ctx context.Context, key, target string) error
	Create(ctx context.Context, nt NewTicket) (Ticket, error)
	FileQuestion(ctx context.Context, q Question) (Ticket, error)
	Link(ctx context.Context, from, to string, kind LinkKind) error
}
```

Every write is read back before it returns nil; a write that did not land wraps `ErrReadBack`.
A key that matches no ticket wraps `ErrNotFound`. `Ticket`, `Query`, `NewTicket`, `LinkKind`
(`LinkBlocks`, `LinkRelates`), `ReadySet`, `Blocked`, `Held`, `Candidate`, `Blocker`,
`Classify`, `Criteria`, `HasCriteria` and `Question` are as they are today.

## StatusLister (new)

A separate, optional interface, so callers that only build tickets need nothing new:

```go
// StatusLister lists the status names a team's tickets can be in.
type StatusLister interface {
	Statuses(ctx context.Context, team string) ([]string, error)
}
```

- Returns the names exactly as `MoveTo`'s `target` and `Query.State` take them, in the
  tracker's own order.
- A team the tracker does not know is an error wrapping `ErrNotFound`, never an empty list
  with a nil error.
- `pack check` and `afm serve --pack` use it to check every status name a pack gives
  (ready, building, in review, done) is one the tracker knows.

Every adapter implements it:

| Adapter | Statuses |
| --- | --- |
| `linear.Client` | the team's workflow states, by team key |
| `filetracker.Tracker` | its configured `Statuses`; the team is ignored |
| `commandtracker.Tracker` | the program's reply to a new `statuses` method |
| `githubtracker.Tracker` | the pack's statuses (open ones, done, closed); a team other than its key prefix is not found |

The command tracker's `statuses` method (added to `docs/contracts/command-tracker.md`):

```json
{"method": "statuses", "args": {"team": "J"}}
```

```json
{"statuses": ["To Do", "In Progress", "In Review", "Done"]}
```

A reply with no `statuses` list is an error naming the method; `not_found` wraps `ErrNotFound`.

## CriteriaWriter (new)

A separate, optional interface, like `StatusLister`, for editing a ticket's Acceptance criteria
list in place:

```go
type CriteriaEdit struct {
	Add    []string
	Remove []string
}

type CriteriaWriter interface {
	EditCriteria(ctx context.Context, key string, e CriteriaEdit) error
}
```

- `Remove` takes out each criterion matching one of its texts; `Add` appends each text not
  already there. A criterion matches by `SameCriterion`: its text with whitespace collapsed
  and curly, prime and back quotes made straight.
- A `Remove` that matches no criterion, or an edit that would leave none, writes nothing and
  wraps `ErrNoCriterion`, naming the criterion.
- The ticket is read back; a write that did not land wraps `ErrReadBack`.

| Adapter | How it writes |
| --- | --- |
| `linear.Client` | rewrites the description's Acceptance criteria section, keeping the rest |
| `filetracker.Tracker` | the same, in the ticket file |
| `commandtracker.Tracker` | sends the new list to the program's `set_criteria` method |
| `githubtracker.Tracker` | rewrites the issue body's Acceptance criteria section, keeping the rest |

`Ticket` and `NewTicket` gain `Parent`, the key of the ticket a ticket sits under: `Get` fills
it and `Create` sets it, checking it reads back.

`Question` gains `Parent`, the ticket it is filed under: the intake's epic, or the parent of the
ticket a run's question blocks or relates to, empty when that has none. `Ticket` gains `Assignee`
and `Unassigned` (the tracker says nobody is assigned; with neither, it did not say).
`linear.Client` assigns a question to its parent's assignee, else its creator, after making the
ticket. `githubtracker.Tracker` assigns it to its parent's assignee, else the parent's author when a
person wrote it, else the operator gh runs as, with or without a parent. A command tracker's program does it itself from `parent`. The file tracker names no people.
A parent or assignee that fails to set is returned with the ticket made, never filed again.

`Assigner` is optional: `AssignAs(ctx, key, from)` gives `key` the assignee of `from` and reads it
back, returning `ErrNoAssignee` when `from` has none (its creator does not count). Linear, GitHub
and command trackers implement it; the file tracker names no people. It is used for tickets a new
requirements version creates, which go to the epic's assignee.

The scheduler applies a ticket request that moves a criterion as an add on each target, then a
remove from the source. A split files the new ticket under the source's parent with the
criterion, links it as blocked by the source, then removes the criterion from the source. The
criterion is checked on the source before anything is filed or edited. Each step is recorded as
a `decision_applied` event on its ticket: `filed` and `linked` (a split's new ticket, blocked by
the source) and `moved` on the source, `criteria` on each target. A failed step is recorded (`criteria_failed`, naming
what was done before it), commented on the source, and the decision reopens for its person; the
source loses the criterion last, so it is never on no ticket.

A request names the requirement clauses its criterion carries (`clauses`), each one the source's
Requirements section or afm's ledger names, checked with the criterion. They move with it:
each target's Requirements section gains them, the source's loses them, and the ledger records the
targets as carrying them and drops the source, recorded as a `requirements` step on each ticket and
named in its comment. An answer with a note to a move onto existing tickets is read by the architect
into per-ticket edits (`plan.RequestEdits`), which may split the criterion's text between source and
target; afm checks them again (only tickets the request names, only the moved criterion off the
source, only clauses the source carries) before making them. A note that cannot be applied reopens
the decision with why, and nothing is edited.

`RequirementsWriter.EditRequirements(ctx, key, RequirementsEdit{Add, Remove})` edits the clause ids
under a ticket's Requirements heading and reads them back; removing an id it lacks changes nothing.

| Adapter | How it writes |
| --- | --- |
| `linear.Client`, `filetracker.Tracker`, `githubtracker.Tracker` | rewrite the description's Requirements section, keeping the rest |
| `commandtracker.Tracker` | sends the new list to the program's `set_requirements` method |

A tracker that can do neither leaves the Requirements edit to a person, and the comment says so.
