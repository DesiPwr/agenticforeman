# Contract: api.work

Package `internal/api` (work.go, servercall.go), its backend in `internal/app` (work.go,
workepics.go), and the web types in `web/src/api/work.ts`. No existing call
changes.

Work is the data under the Work screen of the redesign: what is happening on every server and
where each ticket's time goes. The screen renders it; it works nothing out itself.

## GET /work

This server's part joined with every other server named in `~/.afm/servers.toml`, read in
parallel. `?local=1` returns this server's part only, which is what one server asks another for.

Answer, `200`:

```json
{
  "servers":  [WorkServer],
  "runs":     [WorkRun],
  "tickets":  [WorkTicket],
  "agents":   [WorkAgent],
  "activity": [WorkEvent],
  "epics":    [WorkEpic]
}
```

Every list is `[]`, never `null`. Every entry has `server`: the server's name in servers.toml, this
server's own name (`afm serve --server`), or `""` when it has none. This server's part comes first,
then each peer's in servers.toml's order. A server with no Work screen answers `404`.

### WorkServer

| Field | Type | Meaning |
| --- | --- | --- |
| `name` | string | as `server` above |
| `error` | string, optional | why the server could not be read; its gauges are then zero and it has no other entries |
| `gauges` | WorkGauges | |

### WorkGauges

| Field | Type | Meaning |
| --- | --- | --- |
| `building` | number | tickets building now in running runs |
| `builders` | number | the builder limit, summed over running runs |
| `held_apart` | number | queued tickets the plan holds back (its blockers or conflict set) |
| `holds` | [{`run`, `ticket`, `why`}] | each of them, with why |
| `usage` | number, optional | the plan's weekly Claude usage, 0 to 1; left out while not read |
| `usage_max` | number, optional | the usage at which no new ticket starts |
| `memory_total_bytes`, `memory_free_bytes` | number | from the newest resource sample of a running run; 0 when none |
| `builder_memory_bytes` | number, optional | what a building ticket uses on average; free over it is how many more builders fit |
| `disk_free_bytes` | number | free on the host; 0 when not read |

### WorkRun

`id`, `epic`, `state` (`planned`, `running`, `stopped`, `finished`), `started_at`, `tickets`,
`merged`, `building`. The runs are those planned, running or stopped, and those finished that
started within the last three days, newest first.

### WorkTicket

| Field | Type | Meaning |
| --- | --- | --- |
| `run`, `epic`, `key`, `repo`, `pr` | | |
| `stage` | string | the ticket's state (`queued`, `building`, `review`, `held`, `stalled`, `done`, ...), or `planned` in a run whose plan waits |
| `waits` | string, optional | what it waits on, below; left out while afm works on it or it is done |
| `why` | string, optional | in words |
| `started_at` | RFC 3339, optional | |
| `total_seconds` | number | the sum of its steps |
| `steps` | [{`step`, `seconds`}] | `plan` first (from the run's start to its plan's approval, or now while it waits), then each performance step that took any time, in order: `build`, `checks`, `qa`, `review`, `ci`, `approval`, `merge`, `held`, `stalled`, `queued` |
| `slowest` | string, optional | the step with the most seconds |
| `first` | bool, optional | an operator marked it first in its run, so it takes the next free builder ahead of the rest; left out when not |

`waits`: `builder` (a free builder or room on the machine), `usage` (plan usage to fall under the run's
limit, after a turn was refused for it; `why` names the figure, and it goes on by itself),
`plan` (its blockers or conflict set),
`ticket` (another ticket's lease or merge), `you` (held, stalled, a decision, or a plan to approve),
`ci` (CI, QA or review on its pull request), `approval` (a person's approval on GitHub), `merge`
(ready for a person to merge). A client must show a kind it does not know as it is.

### WorkAgent

`run`, `ticket` (optional), `agent`, `role`, `doing` (its ticket's newest activity line, or
`working`), `since` (optional). The agents of each running run's newest resource sample.

### WorkEvent

`run`, `ticket` (optional), `agent`, `text`, `at`. Each run's start and its tickets' steps as
their timelines say them, across every server, newest first, at most 200.

### WorkEpic

`epic`, `name`, `stage`, `done`, `total`, `now` and `next` (ActivityLine, as Home has them),
`runs`. Progress is the tracker's built of created when afm read them, else the board's done of
the epic's tickets.

## /servers/{name}/{path...}

`GET`, `POST`, `PUT` and `DELETE` make `/{path}` (query included) on the named server with its
token, and answer with its answer as it arrives, so an event stream flows through. The call is
let through here first, as any other: a browser's change carries this page's header. This
server's own name is its own call. An unknown name is `404`; a named server with no token file,
or one that does not answer, `502` saying why. A path under `/servers/` is `404`. Only an API
call is sent on: a method and path the API routes do not serve, such as the sign-in routes under
`/ui/` or the page and its assets, is `404` and reaches no server, so a browser signed in here
cannot mint a sign-in link on another server. A path with `..` is judged by where it lands.
