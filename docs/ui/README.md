# afm UI

The design reference for afm's web UI, agreed on 28 Nov 2026.

`mockup/` holds the two approved screens, the run board and the ticket page, as Design Component
pages (`.dc.html`): each is HTML with its markup inside `<x-dc>` and its data in the `renderVals()`
of the script at the end. Read them for layout, copy, colours and type; they are a reference, not
code to ship. Their data is made up (an "Acme" project with tickets T-12 and T-14), shaped like a
real run.

## The look

| Element | Value |
| --- | --- |
| Type | Inter for text, JetBrains Mono for keys, commits, branches and times |
| Top bar | `#0F172A`, text `#F8FAFC` and `#CBD5E1` |
| Page ground | `#F4F5F7`; cards white with a `#E5E7EB` border and 12 to 14 px corners |
| Accent | indigo `#4338CA`, light `#E0E7FF` and `#EEF2FF` |
| Text | `#111827`, secondary `#4B5563` (both pass 4.5:1 on white) |
| States | merged `#166534` on `#DCFCE7`; building `#1E40AF` on `#DBEAFE`; review `#6B21A8` on `#F3E8FF`; stalled `#9A3412` on `#FFEDD5`; held `#854D0E` on `#FEF9C3` |

Touch targets are at least 40 px high, every control is a real button, link or input, and wide
tables scroll inside their card so the page never scrolls sideways.

## Screens, in build order

1. Run board: runs, run totals, the ticket table and live activity (`mockup/run-board.dc.html`)
2. Ticket page: timeline, agents and their output, CI rounds, findings, cost (`mockup/ticket.dc.html`)
3. Inbox and plan review
4. Resources and plan usage
5. Projects and settings
6. Reports and logs
7. Architect decisions
