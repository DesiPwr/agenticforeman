# Where every feature lives

The UI has three places: Needs you (what waits on the operator, acted on in place), Work (what is
happening and where time goes) and Setup (what afm does alone, repos, connections, capacity). Every
feature the old pages carried moved to one of them. This is the prototype's "Every feature kept, and
where it moves" artboard, as the operator gave it on 2026-12-12, with where each row is in the code
and the old addresses that now redirect to it (`web/src/routes.ts`, `redirectOf`).

Each row has a unit test (named `feature <n>:` in `web/src`) and an end-to-end flow (named
`feature <n>:` in `web/e2e/features.e2e.ts`).

| # | Feature | Today on | New home | Automated or simpler |
|---|---------|----------|----------|----------------------|
| 1 | Epics with stage, PRD and progress | Home | Work: one card per epic | Same data, both servers in one list |
| 2 | Now / Next lines per epic | Home, epic page | Work epic card, and In flight on Needs you | Live, as today |
| 3 | What needs me (needs_me) | Home | Needs you | One feed with Inbox; acted on in place |
| 4 | Inbox sections (decisions, merges, held, red main, disk) | Inbox | Needs you | Same items, same order rules; no second list |
| 5 | Confirm before merge | Inbox, epic page | Needs you Merge button, with confirm | Kept: a merge never happens without you |
| 6 | Dismiss held item with a reason | Inbox | Needs you item menu | Kept; afm-reason holds never reach you |
| 7 | Architect decisions, options, recommendation | Decisions, Inbox, ticket | Needs you (open), ticket panel (history) | Operator choices afm can make, it makes and reports |
| 8 | Decision history: who answered, what afm did | Decisions, ticket | Ticket side panel, and Work epic history | Kept |
| 9 | Plans list and plan page (order, conflict sets, held) | Plans | Needs you Approve item, full plan one click in a panel | Split by repo by afm itself |
| 10 | Approve, reject with reason, dismiss a plan | Plans | Needs you Approve item | Kept, all three |
| 11 | Planning progress (11 of 25 tickets, 4 min) | Plans | Work epic card Now line | Kept |
| 12 | New run: pick tickets by repo or project, paste keys | Plans, Runs | + Start work | Server, repo and base picked by afm |
| 13 | Build epic button | Intake epic page | + Start work (epic key) or Work epic menu | Kept |
| 14 | Start intake from a PRD (upload or link) | Intake | + Start work (doc link or upload) | Following starts on its own |
| 15 | Drafts to review, edit, approve | Intake | Needs you Review drafts item | Opens in place |
| 16 | Following: last read, failures | Intake | Work epic card | A failed read becomes a Needs you item |
| 17 | New version: delta, changed clauses | Intake Versions | Needs you item, side-by-side clauses | Reviewed and drafted before it reaches you, as today |
| 18 | Version history of a document | Intake History | Work epic menu: History | Kept |
| 19 | Ready to merge per epic, merge line order | Intake epic page | Needs you Merge items, in line order | Merge ahead of order kept |
| 20 | Approvals waiting, with tickets unblocked | Home, epic page | Needs you Get review item | Request sent once by afm; shows when |
| 21 | Run cards, run header, stop run | Runs | Work, filter by run; Stop in the run menu | Kept |
| 22 | Run totals and performance (wall clock, waiting) | Runs | Work run panel: Performance | Kept |
| 23 | Ticket table filtered by state, active first | Runs | Work board | Each wait says why |
| 24 | Run activity feed | Runs | Work: Activity | One feed across runs and servers |
| 25 | Ticket page: header, timeline, agents, CI rounds, findings, cost | Ticket page | Ticket side panel from anywhere | Same content, no page change |
| 26 | Agent output (session text and tool calls) | Ticket tabs | Ticket side panel: Output tab | Kept |
| 27 | Send back to builder, resume, rework | Ticket page | Ticket side panel actions | Kept |
| 28 | Morning report (cards and Markdown) | Reports | Setup: Reports, and a daily summary | Kept |
| 29 | Resources: machine, agents, stacks, plan usage, limits | Resources | Status card on every screen, Work gauges | Limits become items only when they block |
| 30 | Projects: fields, other repos, checks, settings, history | Projects | Setup: Repos | A missing repo arrives as a filled-in item |
| 31 | Try a project's ticket stack | Projects | Setup: Repos, Try | Kept |
| 32 | Setup checks (tokens, plugins, runner image) | Setup | Setup | A failing check becomes an item |
| 33 | Logs with level filter | Logs | Setup: Logs | Kept |
| 34 | Search a ticket key, shortcuts, run picker | Top bar | Top bar search opens the ticket panel | Kept, across both servers |

## Each flow seen to fail first

Every flow here was run against a real `afm serve` through `make e2e` (throwaway store, fake Claude
CLI, GitHub and tracker, headless Chromium) with its handler broken, before it was seen to pass.
The breaks were one guard line each and were never committed.

| Broken | Flows that failed |
|--------|-------------------|
| Each part a feature lives in made to render nothing: `WorkPanels`, `Epics`, `RunFilter`, `RunCard`, `Board`, `Activity` (Work); `TicketPanel`; `NeedsPanels`, `StartMore` and the Needs you list (Needs you); `SetupPanels`, `Checks` (Setup); `redirectOf` | All 34 feature flows: 14 in Work, 13 in Needs you, 5 in Setup, 2 everywhere |
| `redirectOf` alone answers undefined | 18 of 92: all 16 old-address flows in `pages.e2e.ts`, and features 17 and 18, which open an old intake or epic address. The other 74 passed |
| `findTicket` (`web/src/shell/TopBar.tsx`) looks on this server alone | 1 of 93: feature 34's search for GAD-2, which only team holds. The panel opened on this server and said GAD-2 was not found in its run, not "GAD-2 on team". The other 92 passed |

## The old pages' flows, moved

The flows that drove the old pages were moved to the new homes; each passes there (`make e2e`, 92 of
92 at the branch head before the cross-server search flow was added, 93 of 93 after).

| Old flow | Now |
|----------|-----|
| Plans > New run with a project and pasted keys plans the tickets, and the run appears under Runs | `flows.e2e.ts`: + Start work > Pick tickets from a project plans the tickets, and the run appears in Work's run filter |
| a run's page lists its tickets once loaded | `flows.e2e.ts`: a run picked on Work lists its tickets once loaded |
| answering an inbox decision changes what the run does | `flows.e2e.ts`: answering a ticket's decision on Needs you changes what the run does |
| a ticket opens in the side panel from the board, from an inbox item and from search | `work.e2e.ts`: the same, from a Needs you item |
| Home, Runs, Inbox, Logs and Projects load with data and no console error | `pages.e2e.ts`: Needs you, Work and Setup load with data; each old address opens its new home with what it showed |

The old pages and their code went in the same commit as their flows' move (712c914), and that
commit's flows were first run against a real server only afterwards (eae8740: 11 of 92 failed
there, each fixed in the flow itself, as its message lists). The order in the branch's history cannot
be changed without rewriting it, which afm's builders do not do. What holds at the branch head is
the substance of the rule: every moved flow and every feature flow passes with the old pages gone.

## Old addresses

| Old address | Redirects to |
|-------------|--------------|
| `#/home`, `#/inbox` | `#/needs` |
| `#/plans` | `#/needs` |
| `#/plans/<run>`, `#/plans?run=<run>` | `#/needs?plan=<run>`: the full plan in Needs you's side panel |
| `#/intake/<id>` | `#/needs?intake=<id>`: the version's drafts and changes in Needs you's side panel |
| `#/runs`, `#/runs/<run>` | `#/work`, `#/work?run=<run>`: Work filtered by the run |
| `#/tickets/<key>?run=<run>` | `#/work?ticket=<key>&run=<run>`: Work with the ticket's side panel |
| `#/decisions?run=<run>` | `#/work?run=<run>&view=decisions` |
| `#/resources?run=<run>` | `#/work?run=<run>&view=resources` |
| `#/intake`, `#/intake/history` | `#/work?view=epics` |
| `#/intake/epic/<key>` | `#/work?epic=<key>`: the epic's side panel, with its menu |
| `#/projects`, `#/projects/<name>`, `#/projects?new=<repo>` | `#/setup?section=repos`, with the project's side panel, or Add a repo filled in |
| `#/reports?run=<run>` | `#/setup?section=reports&run=<run>` |
| `#/logs?run=<run>` | `#/setup?section=logs&run=<run>` |
