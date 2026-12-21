# Linking existing tickets to clauses

A team reviewed this requirements document and wrote its tickets themselves. Your job is only to say which clauses each ticket already carries, so later versions of the document can be kept in step with the tickets. The working directory is the target repo; you may read it.

1. Read `document.md`, `clauses.json` and `tickets.json` in the intake directory. Each ticket has its key, title and description.
2. For each ticket, list the ids of the clauses from `clauses.json` whose behaviour the ticket builds. Leave a clause out unless the ticket clearly builds it; a clause no ticket builds is shown to a person, which is better than a wrong link.
3. Write `mapping.json` in the intake directory, shaped `{"tickets": [{"ticket": "<key>", "clauses": ["<clause id>"]}]}`, with one entry per ticket. Write nothing else, change nothing in the repo, and create or edit no ticket.
