# Contract: intake drafts, approval and creation

Built on the intake's kept drafts. An intake's drafted tickets wait in afm until a person decides
on each, then the approved ones are created in the tracker, linked and read back, and each created
ticket is recorded in the clause ledger against the clauses it carries. Nothing reaches the tracker
before approval. Packages: `internal/drafts` (the rules), `internal/store` (`intake_drafts`,
`intake_ledger`), `internal/api` (`intakedrafts.go`), `internal/app` (`intakedrafts.go`),
`internal/cli` (`intakedrafts.go`).

## Drafts

`drafts.Draft` is one drafted ticket: `ID` (unique in its intake), `Summary`, `Kind`, `Repo`, `Size`,
`Criteria`, `DependsOn` (draft ids, or tracker keys such as `BILL-7`), `Clauses` (clause ids),
`State`, and once created `Ticket`, `URL` and, when held, `Problem`.

| State | Meaning |
| --- | --- |
| `draft` | waits for a person |
| `approved` | will be created |
| `dropped` | will never be created; may be approved again before creation |
| `created` | in the tracker, read back with its criteria and clause ids |
| `held` | in the tracker, but the read-back could not find its criteria or a clause id; `Problem` says which |

- `drafts.Arrive(ds, approval)`: `human` (or empty) starts each as `draft`, `auto` as `approved`.
- `Approve`, `Drop`, `Edit(d, title, criteria)`: refused, wrapping `ErrInTracker`, once a draft is
  `created` or `held`. An edit puts the draft back to `draft`, so nobody approves wording they have
  not seen; an edit with no title or criteria wraps `ErrBadEdit`.
- `Ready(target, ds)` and `Create(ctx, tr, target, ds)` refuse, creating nothing and wrapping
  `ErrNotReady`, while any draft is `draft` (`ErrUndecided`), when none is approved, when a live
  draft depends on a dropped one or on something that is neither a draft nor a tracker key, or on a
  dependency cycle. Otherwise `Create` creates each approved draft without a ticket, dependencies
  first, in `target.Team`, `target.Project` (the epic) and `target.Status` (the pack's ready status),
  links each dependency with `LinkBlocks`, and reads the ticket back. It returns the drafts as they
  now are even on an error, so a retry carries on and never creates a ticket twice.

A created ticket's description is:

```markdown
Repo: web
Size: S

## Acceptance criteria

* The page shows the totals

## Requirements

* prd-billing@v1.3#4.2.1.s2
```

`drafts.ClauseIDs(description)` reads the clause ids back.

## Approval setting

`pack.toml` `[approval] drafts = "human" | "auto"`; left out is `human`. Under `auto`, `POST
/intake/{id}/draft` creates the drafts as soon as they are kept, and its answer carries the
`creation` (a `CreateResult`).

## Store

Migration 34 adds to `intake_drafts`: `state` (default `draft`), `ticket`, `url`,
`problem` and `decided_by`. `store.IntakeDraft` gains the same fields.

- `SaveIntakeDrafts` keeps each draft's `State` (empty is `draft`). Once any draft has a ticket,
  replacing the drafts would lose its key, so it is refused with `ErrExists`.
- `UpdateIntakeDrafts(ctx, id, []IntakeDraft)` keeps each draft's title, criteria, state, ticket,
  URL, problem and who decided (an empty `DecidedBy` keeps the last), in one transaction. A draft
  with a ticket records each of its clauses as `carried` by that ticket in `intake_ledger`, so the
  ledger links each clause to a tracker key. A draft the intake lacks wraps `ErrNotFound`.

## API

| Call | Body | Answer |
| --- | --- | --- |
| `GET /intake/{id}/drafts` | | `[]Draft`, now with `state`, and `ticket`, `url`, `problem` when set |
| `PUT /intake/{id}/drafts/{draft}` | `{"title", "criteria", "by"}` | `Draft`, back in `draft` |
| `POST /intake/{id}/drafts/{draft}/approve` | `{"by"}` | `Draft` |
| `POST /intake/{id}/drafts/{draft}/drop` | `{"by"}` | `Draft` |
| `POST /intake/{id}/approve` | `{"by", "team", "pack"}` | `CreateResult`: approves every waiting draft, then creates |
| `POST /intake/{id}/create` | `{"by", "team", "pack"}` | `CreateResult`: creates, as after a failed try |

When a per-draft decision leaves no draft waiting, the approved ones are created in the same call
with the server's pack, and the answer is the draft as created. `team` is the tracker team the
tickets are created in, empty for the pack's; `pack` a pack directory, empty for the server's. The
epic is the intake's.

`CreateResult` JSON: `epic`, `drafts` (every draft), `created` (keys), `held` (the held drafts) and
`plan`, the command that plans them, such as `afm plan --project "Billing v1" --team BILL`.

| Case | Status |
| --- | --- |
| an unknown intake, one with no drafts yet, or an unknown draft | 404 |
| deciding on a created or held draft; creating while one waits, none is approved, or a dependency is dropped | 409 |
| an edit with no title or criteria; an unknown action; an id that is not a positive number | 400 |
| the tracker failing | 500, with what was created kept |

Go: `api.DraftBackend` (embedded in `api.Backend`) with `DecideDraft(ctx, id, draft,
DraftDecision)`, `ApproveIntake(ctx, id, CreateOptions)` and `CreateIntakeTickets(ctx, id,
CreateOptions)`; the `*api.Client` methods of the same names.

## CLI

`afm intake approve <proposal-id>` already approves a delta's proposal, so the commands on
drafts are grouped under `afm intake drafts`:

```
afm intake drafts <id>
afm intake drafts approve <id> [<draft>...] [--team <key>] [--pack <dir>]
afm intake drafts drop <id> <draft>...
afm intake drafts edit <id> <draft> --title <title> --criterion <text> [--criterion <text>...]
afm intake drafts create <id> [--team <key>] [--pack <dir>]
```

`approve` and `create` print the tickets created, the drafts dropped, any held ticket with its
problem, and the plan command. A held ticket makes the command fail. `approve`, `drop` and `edit`
naming drafts do the same when no draft waits afterwards, since their last decision created the
tickets: they read the whole result with `POST /intake/{id}/create`, which creates nothing twice.
