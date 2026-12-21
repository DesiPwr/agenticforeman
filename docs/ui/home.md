# Home page

The UI opens on Home (`#/home`, or no address at all; `GET /home`). Runs, Inbox, Plans, Intake and
the other pages stay in the side menu as they were.

One card per epic the server knows, newest activity first: the epics afm follows by intake, and the
epics known only from runs planned for them. Each card shows:

- the epic, linking to its page (or, for an epic known only from runs, to its newest run)
- its stage, and for a followed epic the PRD badge and "N of M tickets built"
- "Needs me: N", and below it one link per thing waiting on the person:

| Item | Link |
| --- | --- |
| A review question to answer | the epic's page |
| A run's question to answer | Inbox |
| Drafts or changes to approve (one item, counting each) | the epic's page |
| A run's plan to approve | that plan's page |
| A pull request ready to merge | the epic's Ready to merge (on the epic page: the pull request) |
| A held ticket, with why | the ticket's page in its run |
| A ticket QA sent back, not taken up by a run yet | the ticket's page in the run it was done in |

A ticket counts once, in its newest run.

- the weekly plan usage the epic's runs used so far (each run's first to last reading, summed), and
  the week's usage now as the server last read it

The epic page (`#/intake/epic/<key>`) has the same "Needs me" section at its top.

A server with no epics shows only a short "Start with an epic and its PRD" form: the epic key and
the PRD's path, as on Intake.
