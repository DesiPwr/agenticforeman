# Contract: command tracker

Package `internal/tracker/commandtracker`: a `tracker.Tracker` that runs a program the operator
names, so a team can use a tracker afm has no adapter for (Jira, for example) through its own
script. The script lives with the team, not in afm.

## How afm runs the program

- `New(Config{Program, Args, Env, Timeout})`. `Program` is an absolute path. `Args` are passed
  as they are on every call. `Env` is the program's environment, afm's own when nil; afm's keys
  (`LINEAR_API_KEY`, `GH_TOKEN`, `GITHUB_TOKEN`) are always taken out. `Timeout` caps one call,
  30 seconds when zero.
- One call, one run. The program is started directly, with no shell, in its own process group,
  so a timeout stops whatever it started too.
- afm writes one JSON request to stdin: `{"method": "<method>", "args": {...}}`.
- The program writes one JSON object to stdout and exits 0. Anything on stderr is kept for
  errors: afm quotes its last 5 lines. An error reply's `message` is cut the same way.

## Errors

A reply with an `error` field is a failure:

```json
{"error": "not_found", "message": "no ticket J-9"}
```

| Reply or outcome | afm returns |
| --- | --- |
| `"error": "not_found"` | an error wrapping `tracker.ErrNotFound`, with the message |
| any other `error` | an error naming the method, the code, the message and stderr |
| non-zero exit | an error naming the method, the exit status and stderr |
| no reply within the timeout | an error naming the method, saying it timed out, and stderr |
| stdout that is not valid JSON | an error naming the method and stderr |

Use `not_found` only for a ticket key that matches no ticket.

## Tickets

A ticket in a reply:

| Field | Type | Meaning |
| --- | --- | --- |
| `id` | string | the tracker's own id; may equal `key` |
| `key` | string | required; the key people use, as in `J-12` |
| `title` | string | one line |
| `url` | string | where a person opens it |
| `description` | string | Markdown; afm finds the acceptance criteria in it |
| `priority` | int | 1 urgent, 2 high, 3 medium, 4 low, 0 none |
| `status` | string | the status's name |
| `project` | string | the project's name; needed in `list_ready` replies to `keys` |
| `labels` | string list | |
| `comments` | string list | bodies, oldest first; `get` only |
| `blocks` | string list | keys of the tickets this one blocks; `get` only |
| `related` | string list | keys of related tickets, either way round; `get` only |
| `blockers` | list of `{"key", "done", "status"}` | the tickets blocking this one; `list_ready` only. `status` is the blocker's status name, optional |
| `parent` | string | key of the ticket this one sits under, such as its epic; empty for none |
| `assignee` | string | the name of who it is assigned to; empty for nobody. Optional: leave it out (or null) and afm says it was not told |

afm reads every write back with `get`, so `get` must report `comments`, `blocks` and `related`
as the tracker has them.

## Methods

### list_ready

The tickets in one status, in the tracker's priority order, each with its blockers. `done` says
whether a blocker is finished, in the tracker's done category. `status` names the blocker's status,
so afm can tell one closed without its work done, in a status the pack lists under `[tracker]
closed` (such as `WONT DO`): it will never merge, so it holds nobody. afm sorts them into ready,
blocked and held itself: a ticket with no `Acceptance criteria` section is held, one with a
blocker neither done nor closed is blocked. `project`
may be empty, meaning any project. Return `"tickets": []` when there are none.

When `keys` is given (comma-separated, as in `"J-12,K-3"`), return exactly those tickets instead,
whatever their status, project or team, each with its `status` and `project`. Leave out a key
you cannot read. afm leaves out, and says why, any picked ticket that is missing from the reply
or not in `state`. A program that ignores `keys` sends no `status`, so every picked ticket is
left out rather than built by mistake.

```json
{"method": "list_ready", "args": {"team": "J", "project": "Payments", "state": "Todo"}}
```

```json
{"tickets": [{"id": "10012", "key": "J-12", "title": "Refunds", "url": "https://jira.example/browse/J-12",
  "description": "## Acceptance criteria\n\n* A refund ...", "priority": 2,
  "blockers": [{"key": "J-9", "done": true, "status": "Done"}]}]}
```

### get

One ticket, with its comments and links.

```json
{"method": "get", "args": {"key": "J-12"}}
```

```json
{"ticket": {"id": "10012", "key": "J-12", "title": "Refunds", "url": "https://jira.example/browse/J-12",
  "description": "## Acceptance criteria\n\n* A refund ...", "priority": 2, "status": "Todo",
  "labels": ["payments"], "comments": ["Started."], "blocks": ["J-14"], "related": []}}
```

### comment

Add a Markdown comment. afm reads the ticket before and after, and checks it has one more comment
and the last is this one (ends trimmed).

```json
{"method": "comment", "args": {"key": "J-12", "body": "PR opened: https://..."}}
```

```json
{}
```

### move_to

Move the ticket to the status named `target`, by whatever transition gets it there. afm skips
the call when the ticket is already there, and checks `status` afterwards.

```json
{"method": "move_to", "args": {"key": "J-12", "target": "In Review"}}
```

```json
{}
```

### create

Make a ticket and return its key. `status` may be empty, meaning the tracker's first status.
`parent`, sent only when set, is the key of the ticket to create it under. afm then reads it
back and checks title, description (ends trimmed), priority, labels (any order) and, when
asked for, status and parent.

A question for a person (label `question`) is sent with its epic as `parent`: the intake's epic, or
the parent of the ticket the question blocks or relates to. afm does not assign it. The program does,
from `parent`: look up the epic's assignee, else its creator, and assign the question to them, so
they are notified. Report it as `assignee` in `get`, empty when there is no owner, and
`afm decide ask` says who has the question or that it has no assignee.

Once the ticket exists, reply with its `key` even when its parent or assignee could not be set. An
error, or no `key`, tells afm no ticket was made, and it tries to file the question again.

```json
{"method": "create", "args": {"team": "J", "project": "Payments", "status": "Todo",
  "title": "Q: which refund window?", "description": "**Context:** ...", "priority": 0,
  "labels": ["question"], "parent": "J-10"}}
```

```json
{"key": "J-15"}
```

### link

Record that `from` relates to `to`. `kind` is `blocks` (from must finish before to) or
`related`. afm skips the call when the link is already there, and checks afterwards that
`from`'s `blocks` lists `to`, or for `related` that either ticket lists the other.

```json
{"method": "link", "args": {"from": "J-15", "to": "J-12", "kind": "blocks"}}
```

```json
{}
```

### unlink

Remove a link `link` recorded, with the same `from`, `to` and `kind`; for `related`, remove
it from whichever ticket lists it. afm skips the call when the link is not there, and checks
afterwards that it is gone. afm calls it to unlink a question ticket an older afm filed as
blocking the ticket that asked; a program without it replies `bad_request`, afm logs that, and
the question still moves to done, which unblocks the ticket.

```json
{"method": "unlink", "args": {"from": "J-15", "to": "J-12", "kind": "blocks"}}
```

```json
{}
```

### assign

Assign a ticket to `assignee`, a name as `get` returns it. afm calls it for a ticket it creates
when a new requirements version brings new work, with the epic's assignee, and reads the ticket
back. A program without it replies `bad_request`, and afm reports the ticket as left unassigned.

```json
{"method": "assign", "args": {"key": "J-15", "assignee": "ann"}}
```

```json
{}
```

### set_criteria

Replace a ticket's acceptance criteria list with `criteria`, in order, wherever the tracker
keeps them (an acceptance-criteria field, or the description's `Acceptance criteria`
section). afm works out the list itself: it reads the ticket with `get`, removes each
criterion asked by its text (whitespace collapsed, curly quotes made straight), adds the new
ones, and refuses the edit before calling when a criterion to remove matches none. It then
reads the ticket back with `get` and checks that the criteria found in `description` carry
every added one and none of the removed ones, so `get` must show the new list there. afm
calls it when a ticket request moves a criterion between tickets or splits one into a new
ticket. A program without it replies `bad_request`, which afm reports as unsupported.

```json
{"method": "set_criteria", "args": {"key": "J-12", "criteria": ["A chargeback is recorded", "It is fast"]}}
```

```json
{}
```

### set_requirements

Optional. Replace the requirement clause ids a ticket lists with `requirements`, in order, wherever
the tracker keeps them (the description's `Requirements` section, one id per list item). afm works
out the list itself from `get`, calls it when a ticket request moves a criterion and the clauses it
carries between tickets, then reads the ticket back with `get` and checks the ids found under the
description's `Requirements` heading. A program without it replies `bad_request`: afm moves the
criterion and its clauses in its own ledger, and comments that a person must edit the Requirements.

```json
{"method": "set_requirements", "args": {"key": "J-12", "requirements": ["prd@v1.2#7.s8", "prd@v1.2#7.s9"]}}
```

```json
{}
```

### statuses

The status names a team's tickets can be in, exactly as `move_to`'s `target` and
`list_ready`'s `state` take them. `afm pack check` and `afm serve --pack` use it to check the
pack's status names. Reply `not_found` for a team the tracker does not know.

```json
{"method": "statuses", "args": {"team": "J"}}
```

```json
{"statuses": ["To Do", "In Progress", "In Review", "Done"]}
```

### find_question

Optional. The first open (not done) question in `team` and `project` (any project when empty)
whose description has a line equal to `afm marker: <marker>`, as `get` returns a ticket. Reply
`not_found` when there is none. afm asks before filing a decision's question, with the marker
`afm-decision-<id>`, and links the one found instead of filing another. A program without it
replies `bad_request`; afm then files without looking.

```json
{"method": "find_question", "args": {"team": "J", "project": "Payments", "marker": "afm-decision-8"}}
```

```json
{"ticket": {"key": "J-15", "title": "Q: which refund window?", "...": "..."}}
```

### history

Optional. The ticket's status moves and comments, oldest first, in the order they happened,
whoever made them. A move is `{"moved": "<status>"}`, a comment `{"author": "...", "body": "..."}`.
Reply `not_found` for a key that matches no ticket. When a ticket is planned and the pack names a
`qa_failed` status, afm reads it: a ticket moved to `qa_failed` since it last moved to the `done`
status (or since afm's own `Merged:` comment) is a QA rework, even when a person moved it back to
the ready status by hand, and its builder gets the comments since that merge as the tester's. A
program without it replies `bad_request`; afm then plans the ticket as before.

```json
{"method": "history", "args": {"key": "J-12"}}
```

```json
{"history": [{"moved": "Done"}, {"author": "Tess", "body": "AC-08 failed"}, {"moved": "QA Failed"},
  {"moved": "To Do"}]}
```

### FileQuestion

There is no `file_question` method. afm writes the question ticket itself, so every tracker
files questions the same way, then calls `create` and `link` (`blocks`), each read back. A
question about a builder's ticket request is linked `related` instead, so it never holds up
the ticket that asked. Its description ends with the marker line `afm marker:
afm-decision-<id>`.

A `create` whose ticket reads back other than asked (a title the tracker shortened, say) still
made the ticket: afm keeps its key, links it, notes the difference on the decision and never
files it again.

## Tests

`commandtracker_test.go` builds `testdata/faketracker`, a fake program keeping tickets in a JSON
file, and runs every method against it, plus a not-found reply, a bad reply, a failing exit, a
timeout and writes that report success without landing.
