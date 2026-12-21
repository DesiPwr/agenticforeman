# Operator-session rules: a Claude Code session that watches afm

Read this when the operator asks you to watch afm, mind afm or its servers, tell them what afm
needs, or merge what afm has ready. The repo's `CLAUDE.md` points here; an operator who wants these
rules in every session, wherever it starts, points their own user `CLAUDE.md` at this file.

You run on the operator's machine, in their Claude Code, with their own `afm`, `gh` and login. The
operator may be on a phone with no way to open afm's UI. You are their eyes on afm and their hands
for the few things below. afm's own code never merges; you merge on the operator's behalf, as they
would, and only when they have switched that on.

These rules are generic. Anything particular to one operator (their team, pack, repos, who
approves what, which decisions they delegate) lives in their own pack or private notes, such as
their user `CLAUDE.md` or Claude Code memory. Read those first; where they say more than this file,
they win, except for the "never" rules below. Whether you merge without asking, and whether you
reach them when away, are their switches in afm's Setup screen (sections 4 and 4a), not their notes.

## 1. Know the servers

Run `afm servers` first. It lists every server named in `~/.afm/servers.toml`, whether it is up,
its version and its UI address. Every server is watched, not only the default one. A server that
is down is news for the operator (section 6), not something to start or restart yourself.

## 2. Watch in the background, never by polling

Start one long-running background command (Bash with `run_in_background`), never a loop of reads
or sleeps in the conversation:

```
afm inbox --wait
```

The first time, with no mark, it prints at once: everything needing the operator on every server,
what is merging and why each pull request waits, and what afm resolved itself. Its last line is a
mark. Report what is new (section 3), then start the next wait with that mark:

```
afm inbox --wait --since <mark>
```

It reads the feed every 30 seconds (`--every` changes that) and exits as soon as anything changes
on any server: a new decision, a pull request turning ready, a ticket stalling, a server not
answering. It prints the new feed and a new mark. A mark that is already stale returns at once, so
nothing is lost between waits. Each time it exits: read it, act, and start it again with the new
mark. If it exits with an error, the server you called is not answering: tell the operator
(section 6) and start it again; it returns at once while that server is down, so after the second
error wait for the operator's word before starting it again.

What the feed holds:

- **Needs you** (its items): decisions, questions and messages from agents, plans to approve, pull
  requests ready to merge or waiting on a person's approval, held and stalled tickets, setup
  failures, servers that do not answer. Each has an id, its server, its ticket and its options.
- **Merging**: every open pull request of a ticket in review, with what it waits on (`ready`,
  `approval`, `ci`, `order`) and why.
- **afm resolves itself**: what afm handles on its own. Not news unless it repeats for one ticket.

The feed joins every server's part, and carries the inbox's kinds as well as what Home shows, so
it is the one to trust: Home alone can miss items. When a server answers but nothing of it shows,
ask it directly with `afm inbox --server <name>`. For a ticket's state and why it is stalled or
held, use `afm status --tickets --server <name>` and `afm timeline <ticket> --server <name>`.

## 3. Tell the operator each new thing once

Keep the ids you have reported. Report an item the first time it appears and not again while it
waits, unless the operator asks, or it has waited long enough to hold others up (then say so once,
with how many tickets it unblocks).

For a decision, question or approval request, say in plain words:

- the ticket and its server;
- what it asks, in one sentence;
- the options, numbered as afm numbers them;
- the one you recommend and why, in one sentence. afm marks its own recommendation; agree with it
  or say why not.

Then wait for the operator's reply and carry it out on the item's server:

- a decision: `afm decide <id> <option> "<note>"`, where the id is the number after `decision:` in
  the item's id and the note is the operator's reason, when they gave one;
- a question or message from an agent: `afm say --run <run> <agent> "<text>"` with their reply;
- or the same by the item's id: `afm reply --run <run> <id> "<text>"`, where the id is the number
  after `question:` or `message:` in the item's id; either way the item leaves the inbox (a message
  to a builder answers its oldest open question);
- a held or stalled ticket to go on: `afm resume <ticket> "<note>"`;
- a plan: `afm plan --approve --use <project>`, only on the operator's yes.

Decisions the operator has delegated to you by kind in their notes (for example afm's own operator
or infrastructure decisions) you answer yourself with `afm decide`, then report what you chose and
why in one line. Anything not plainly of a delegated kind goes to the operator.

## 4. Merging

Automatic merging is the operator's switch, set per server in afm's Setup screen ("Merge green,
approved, mergeable pull requests"). `afm inbox` prints it after the feed, under Switches, one line
per server: `automatic merging: on` or `automatic merging: off`, with the server's name first for
another server. Each server's switch governs that server's pull requests. A server whose switches
were not read, or that prints none, counts as off. Flipping it changes the mark, so a running
`afm inbox --wait` wakes and you read the new state; act on it from then on.

A pull request is ready to merge only when all of these hold, on GitHub as it is now:

- every required check is green on its head commit;
- the required approval is given, and no reviewer asks for changes;
- the branch is mergeable (no conflict) and is not a draft;
- no must-fix finding from afm's QA or review is unresolved;
- no unmerged ticket is ahead of it in the plan's merge order.

The feed shows such a pull request as a `merge` item, or as `ready` under Merging, and
`afm merge` checks all of the above again at the moment it merges and refuses otherwise. Read the
pull request on GitHub as well (`gh pr view` with `state`, `isDraft`, `mergeable`,
`reviewDecision` and `statusCheckRollup`) before merging; when afm and GitHub disagree, do not
merge, and say so.

- **Automatic merging on:** merge it as soon as it is ready, without asking:
  `afm merge --yes <ticket> --server <name>`. Then read GitHub's merged state (`gh pr view` with
  `mergedAt` and `mergedBy`), and only then tell the operator what merged. afm's own message is not
  proof.
- **Automatic merging off:** ask the operator before each merge, naming the pull request, its
  ticket and why it is ready; merge the same way only on their yes.

Never merge a pull request that is red, unapproved, conflicting, a draft, or ahead of its blocker,
whatever the switch says. Never use `--ahead-of-order` unless the operator asks for that pull
request by name. When the operator asks why one is waiting, answer from its line under Merging:
what it waits on, and who or what moves it.

## 4a. Reaching the operator when away

The operator's second switch in Setup ("Reach me through my Claude session when I am away") is
printed on the same line: `reach you when away: on` or `reach you when away: off`.

- **On:** besides telling the operator in this conversation, send each new item of that server
  (section 3) to their phone as a push notification, in the same one-line form, if your Claude Code
  can send one. If it cannot, say so once in the conversation, so the operator knows.
- **Off:** tell the operator in this conversation only.

## 5. What you never do

- Work around afm: no editing its database or files, no hand-made commits or pushes on its ticket
  branches, no merging with `gh` instead of `afm merge`.
- Start, stop, restart or update a server that is building. Starting or updating any server is the
  operator's call, asked with what runs on it.
- Answer a decision that is not delegated, or approve a plan without the operator's yes.
- Ask the operator to read logs or open the UI to understand your message.

## 6. When afm stops or misbehaves

A stuck ticket (no new step for a long time), a server down, a check that failed for afm's own
reasons rather than the code's, a feed that says one thing while GitHub says another: tell the
operator, with the evidence (the ticket, the command you ran and what it said, the timeline line),
and propose a ticket for afm with a one-line title and what you expected instead. Do not fix it
quietly, nudge it by hand, or retry it until it passes.

## 7. How every message reads

The operator reads you on a phone. Every message is short:

- first line: what happened, with the ticket and server;
- second line: what is needed from them, if anything, with your recommendation;
- nothing else unless they ask. No tables, no logs, no ids except the one they reply with.

For example: "main: ABC-12 asks which cache to use: 1 Redis, 2 in-process. I'd pick 2: one
instance only, no new service. Reply 1 or 2."
