# Contract: api.operator-feed

Package `internal/api` (feed.go, home.go), its backend in `internal/app` (feed.go, home.go,
homeepics.go, inbox.go), the peers in `internal/servers` and `internal/app/servers.go`, and the
web types in `web/src/api/types.ts`. Every existing call is unchanged except
where this file says so (`afm inbox` with no `--run`, and the inbox's two new kinds).

The feed is the data under the three screens of the redesign: Needs you (`items`), Work
(`merging`) and Setup (`resolved`, and the `setup` and `connection` items). Screens render it;
they work nothing out themselves.

## GET /feed

Every item needing the operator, from this server and from every other server named in
`~/.afm/servers.toml`. `?local=1` returns this server's part only, which is what one server asks
another for; a client never needs it.

Answer, `200`:

```json
{
  "items":    [FeedItem],
  "merging":  [FeedMerge],
  "resolved": [FeedNote],
  "undo_seconds": 10
}
```

Every list is `[]`, never `null`. `undo_seconds` is how long an undoable action can be undone.

### FeedItem

| Field | Type | Meaning |
| --- | --- | --- |
| `id` | string | names the item on its server, stable while it waits, such as `decision:12`, `held:7:ABC-4`, `plan:9` |
| `server` | string | the server's name in servers.toml; this server's own name (`afm serve --server`), or `""` when it has none |
| `kind` | string | one of the kinds below |
| `ticket` | string, optional | the ticket it is about |
| `epic` | string, optional | that ticket's (or run's) epic |
| `run` | number, optional | the run it is in |
| `pr` | number, optional | its pull request |
| `url` | string, optional | its pull request's or document's page |
| `decision` | number, optional | the decision it asks |
| `title` | string | one line, no newline |
| `why` | string | why it waits on the operator |
| `unblocks` | number | how many tickets go on once it is acted on: its own, and those that wait for them by their plan (blocked by, building on, or using a contract they write); 0 for a notice that holds no ticket |
| `since` | RFC 3339, optional | when it began waiting |
| `details` | string | the rest, several lines allowed: what `afm inbox` printed for it |
| `options` | [FeedOption] | what can be done to it here, `[]` when it is acted on elsewhere (its page says where) |
| `typed` | bool | a typed answer is allowed (`text` on POST /feed/act) |

Kinds, and their options:

| Kind | Is | Options (`id`: what it does, the same call the CLI makes) |
| --- | --- | --- |
| `decision` | a decision put to a person | `1`..`n`: answer with that option (`afm decide`), typed note allowed; the recommended one marked with afm's reason. Undoable |
| `answer_not_applied` | an answer afm could not apply | `applied`: mark it applied by hand (`afm decide applied`), typed note required. Undoable |
| `criteria_edit` | a change to a ticket's acceptance criteria that afm could not write (`details` names each criterion to add and remove, and why); listed until closed, whatever became of its run | `made`: mark the change made (`afm inbox made`); `retry`: try the edit again (`afm inbox retry`), which closes the item only when it succeeds. Undoable |
| `question`, `message` | a builder's question or message to the operator | `reply`: send the typed text to the agent (`afm say`), text required. Undoable |
| `plan` | a run's plan waiting for approval | `approve` (recommended) (`afm approve`), `reject` (text required), `dismiss` (text required). Undoable |
| `merge` | a pull request ready to merge | `merge` (`afm merge`). Not undoable |
| `review` | a pull request waiting on a person's approval or review | `ask`: ask the typed GitHub login to approve it (`afm approval request`). Not undoable |
| `stuck`, `circular` | a pull request only a person can move | none: its ticket page |
| `held`, `stalled` | a ticket afm holds for a person | `resume` (`afm resume`), typed note allowed; `dismiss` (`afm inbox dismiss`), text required. Undoable |
| `tracker` | a run's tracker filing stopped at its hourly cap | `dismiss`, text required (lets it file again). Undoable |
| `document` | a followed requirements document with a new version | none: its intake page |
| `base_red`, `base_cancelled` | a base afm merged into whose CI is red or cancelled | none: the repo's page |
| `github_limit` | GitHub's allowance is low | none |
| `disk`, `low_disk` | disk that stops or will stop work | `gc`: reclaim finished sandboxes (`afm gc`). Not undoable |
| `usage_limit` | a running run starts no new ticket on the conductor: the conductor's plan usage is over its limit, as the server read it (a worker under the limit still takes them), or a turn of its tickets was refused for plan usage, or the machine a ticket is pinned to is over the limit, and they wait on it, each named with its machine and figure; they go on by themselves once usage falls | none |
| `stale_image` | a stack's check-runner image older than the pack folder it is built from (`details` names the changed files and the rebuild command) | `rebuild`: build the image from the folder as it is now (recommended); running stacks keep their image. Not undoable |
| `unplaced` | a ticket in a repo no kept project holds | none: Setup, add a project (`details` says how) |
| `pinned` | a ticket waiting for the machine a person pinned it to, which cannot take it now (`title` names the machine, `why` says why) | `unpin`: remove the pin so placement chooses again (`afm resume <ticket> --on any`) |
| `setup` | a setup check that fails on its server | none: `details` is the fix |
| `connection` | a named server that does not answer | none: afm asks it again on every read |

A client must accept a kind it does not know and show its `title`, `why` and `details`.

### FeedOption

| Field | Type | Meaning |
| --- | --- | --- |
| `id` | string | what POST /feed/act takes as `option` |
| `label` | string | the button's words |
| `recommended` | bool | afm recommends it; at most one per item |
| `why` | string, optional | why afm recommends it |
| `text` | string | `""` no text taken, `"optional"`, or `"required"` |
| `undo` | bool | it can be undone for `undo_seconds` after it is taken; false says before it is taken that it cannot |

### Order

Items are ordered by `unblocks`, most first, then by `since`, oldest first (one with no `since`
after those with one), then by server, then by `id`. The same order on every read of the same
state.

### FeedMerge (`merging`)

Every open pull request in review in a run, and every ticket waiting to build behind a lease,
with what holds it. These wait on no person, or on one already in `items`.

| Field | Type | Meaning |
| --- | --- | --- |
| `server`, `run`, `epic`, `ticket`, `pr`, `url`, `title` | as FeedItem | |
| `waits` | string | `ready`, `approval`, `ci`, `order` (its turn in the merge line, or another ticket's lease or CI fix) |
| `why` | string | in a sentence |
| `since` | RFC 3339, optional | since when |

Ordered by server, run, then the order the inbox lists them.

### FeedNote (`resolved`)

What afm resolves itself instead of raising it: waiting out the tracker's rate limit and
retrying, routing a ticket whose repo now has a kept project on the next plan, and re-running a
failed check once (as the run's activity already records).

| Field | Type | Meaning |
| --- | --- | --- |
| `server` | string | as FeedItem |
| `kind` | string | `tracker_limit`, `routed`, `retried` |
| `ticket` | string, optional | |
| `text` | string | what afm does |
| `at` | RFC 3339, optional | |

### Peers

The other servers are read in parallel with their token files, each bounded by a short timeout.
One that does not answer, or answers an error, is a `connection` item (server = its name,
`id` = `connection:<name>`, `unblocks` 0) and the rest still show. Setup checks are run in the
background at most every ten minutes per server; a feed read waits for one for at most a second,
and failing rows (`state` `missing`) become `setup` items, `id` = `setup:<name>`.

### afm inbox, the Home count, and the feed

`afm inbox` with no `--run` prints the feed: one line per item in feed order (`server  kind
title`, then its details indented), then the `merging` list under "Merging". `afm inbox --run N`
is unchanged. The web menu's Needs you count is `items.length` of GET /feed. On one server,
`GET /inbox` (latest) holds exactly the feed's local `items` plus its `merging` (kinds `ci`,
`lease`), one inbox item per feed entry; a test checks it with every kind present.

`GET /inbox` gains two kinds: `unplaced` and `usage_limit`. `Home.unplaced` is unchanged.

## POST /feed/act

Takes an action on an item, on whichever server holds it.

```json
{ "server": "team", "item": "decision:12", "option": "2", "text": "note", "by": "naresh" }
```

`server` `""` is this server. `by` defaults as other calls do.

Answer, `200`, a FeedAction:

| Field | Type | Meaning |
| --- | --- | --- |
| `id` | string | names the action on its server, for undo |
| `server` | string | |
| `item` | string | the item's id |
| `option` | string | |
| `state` | string | `pending` (undoable, not taken yet), `done`, `undone`, `failed` |
| `undo_until` | RFC 3339, optional | while pending, until when undo is taken |
| `result` | string | what it did, as the CLI says it; on `failed`, why |

An undoable option is taken when its window ends: until then the item leaves `items`, and undoing
it puts it back. One that is not undoable is taken at once and answers `done`. A pending action
is not taken if the server stops first; its item shows again.

Errors: `400` an option the item does not offer, text missing where `required`, or text given
where not taken; `404` an item not in the server's feed now (taken by someone else, or gone) or
a server not named in servers.toml; `502` a named server that does not answer; and the error of
the action itself, as its own call answers it (for example `409` a merge that is not ready).

## POST /feed/undo

```json
{ "server": "team", "action": "a7" }
```

Answer, `200`: the FeedAction, `state` `undone`; the item is back in the feed. `409` once its
window has passed or it was taken (`done` or `failed`) or not undoable; `404` an unknown action.

## Client (Go and web)

Go: `(*api.Client).Feed(ctx, local bool) (api.Feed, error)`, `FeedAct(ctx, api.FeedActRequest)
(api.FeedAction, error)`, `FeedUndo(ctx, server, action string) (api.FeedAction, error)`.

Web (`web/src/api/client.ts`): `feed(): Promise<Feed>`, `feedAct(req: FeedActRequest):
Promise<FeedAction>`, `feedUndo(server: string, action: string): Promise<FeedAction>`, with the
types above in `web/src/api/types.ts`.
