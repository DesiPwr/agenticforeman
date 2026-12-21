# Intake output contract

You work in an intake directory afm gives you. afm wrote two files there:

- `document.md`: the requirements document, as written.
- `clauses.json`: its clauses, a list of `{"id", "requirement", "sentence", "label", "text", "answers"}`. A clause id such as `prd-billing@v1.3#4.2.1.s2` names one sentence of one requirement. Every clause you refer to must be one of these ids. `answers`, present only when drafting, are people's answers to review's questions about the clause: read the clause as they settle it, and where an answer and the text disagree, the answer wins.

afm reads only the files below, checks each against this contract, and rejects one that breaks it, naming the field. Write valid JSON, with every required field, and nothing else afm needs.

## questions.json (review writes it)

```json
{
  "answered": [
    {"question": "Is there an invoices table?", "answer": "Yes, with net and tax columns", "source": "db/schema.sql:12"}
  ],
  "questions": [
    {"id": "Q1", "question": "Round tax half up or half even?", "owner": "product",
     "options": ["Half up", "Half even"], "recommended": 1, "reason": "Matches the ledger the finance team keeps",
     "clauses": ["prd-billing@v1.3#4.2.1.s2"]}
  ]
}
```

- `answered` (required, may be empty): questions a lookup settled. Each needs `question`, `answer` and `source`, where you found it.
- `questions` (required, may be empty): questions only a person can answer. Each needs `id`, `question`, `owner` (who decides), at least two `options`, and `recommended`, the number of the option you recommend, counting from 1. `reason` (why you recommend it) and `clauses` (the clauses the answer settles) are optional. Each question goes to its owner, and drafting waits until every one is answered; the answer is recorded against the clauses named.
- `tracker_key` (optional): the key of a tracker ticket, such as `ABC-37`, that is already open and asks the same question. afm links the question to it instead of filing another, and an answer given there (a comment starting `Answer:` that names an option) settles it.

## drafts.json (draft writes it)

```json
{"tickets": [
  {"id": "T1", "title": "Money type that rounds to cents", "kind": "foundation", "repo": "api", "size": "S",
   "criteria": ["Amounts round half up to cents"], "clauses": ["prd-billing@v1.3#4.2.1.s2"]},
  {"id": "T2", "title": "Show invoice totals", "kind": "consumer", "repo": "web", "size": "M",
   "description": "## Story\n\nAs a buyer, I want to see my invoice's totals, so that I know what I pay.\n\n## Scope\n\nThe invoice page only. Not in it: exports.",
   "criteria": ["Totals show net, tax and gross"], "clauses": ["prd-billing@v1.3#4.2.1.s1"],
   "depends_on": [{"id": "T1", "reason": "the Money type its totals are kept in"}]}
]}
```

- `tickets` (required, at least one). Each needs a unique `id`, `title`, `kind` (`foundation` or `consumer`), `repo`, `size` (`S`, `M` or `L`), at least one acceptance criterion in `criteria`, and at least one clause in `clauses`.
- `description` (optional, Markdown): every part of its ticket that is not a title, criterion, clause or dependency goes here, in the order and under the headings the drafting skill wants. afm shows it on the draft and writes it into the ticket as given, beside afm's own Repo, Size, Acceptance criteria and Requirements sections, so do not repeat those here.
- `depends_on` (optional) names the other tickets this one waits for. Each entry is a ticket id, or `{"id": "T1", "reason": "..."}` where `"reason"` says the interface, table or contract it runs through; afm shows the reason on the draft and writes it into the ticket.
- A criterion that keeps behaviour "unchanged" where a clause the ticket carries changes it undoes that clause; afm flags it in the ledger.

## ledger.json (draft writes it)

```json
{"clauses": [
  {"clause": "prd-billing@v1.3#4.2.1.s1", "status": "carried", "tickets": ["T2"]},
  {"clause": "prd-billing@v1.3#9.1.s1", "status": "deferred", "reason": "Exports wait for phase 2"}
]}
```

- `clauses` (required): one entry for every clause in `clauses.json`, and no others. A clause left out is recorded as uncarried, and intake does not move on until a person carries or marks it.
- Each needs `clause` and `status`: `carried` (with `tickets`, ids from drafts.json that list the clause in their `clauses`), `nothing_to_build` or `deferred` (each with a `reason`).
