package store

import (
	"context"
	"database/sql"
	"fmt"
)

// migrations are applied in order, once each. The schema version is kept in
// SQLite's user_version, so a migration is never edited after release: a
// change is a new entry at the end.
var migrations = []string{
	`CREATE TABLE runs (
		id         INTEGER PRIMARY KEY,
		epic       TEXT NOT NULL,
		started_by TEXT NOT NULL,
		state      TEXT NOT NULL,
		started_at TEXT NOT NULL
	);
	CREATE TABLE tickets (
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		key        TEXT NOT NULL,
		state      TEXT NOT NULL,
		branch     TEXT NOT NULL,
		pr         INTEGER NOT NULL,
		attempts   INTEGER NOT NULL,
		updated_at TEXT NOT NULL,
		PRIMARY KEY (run_id, key)
	);
	CREATE TABLE sessions (
		id         TEXT PRIMARY KEY,
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		ticket_key TEXT NOT NULL,
		role       TEXT NOT NULL,
		runtime    TEXT NOT NULL,
		created_at TEXT NOT NULL
	);
	CREATE INDEX sessions_run ON sessions(run_id);`,
	// 2: when each ticket started, for elapsed time in afm status. Older
	// tickets take their last update, the best time left to know.
	`ALTER TABLE tickets ADD COLUMN started_at TEXT NOT NULL DEFAULT '';
	UPDATE tickets SET started_at = updated_at WHERE started_at = '';`,
	// 3: the afm version that ran each run, for afm status.
	`ALTER TABLE runs ADD COLUMN version TEXT NOT NULL DEFAULT '';`,
	// 4: when each ticket's pull request opened, for time to pull request in
	// afm status. Older tickets stay empty: the time was never recorded.
	`ALTER TABLE tickets ADD COLUMN pr_opened_at TEXT NOT NULL DEFAULT '';`,
	// 5: the hub's coordination records. Every one carries its run id, and
	// child records reference their parent by (run_id, name), so a record can
	// never point into another run.
	`CREATE TABLE messages (
		id         INTEGER PRIMARY KEY,
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		sender     TEXT NOT NULL,
		recipient  TEXT NOT NULL,
		kind       TEXT NOT NULL CHECK (kind IN ('info', 'question', 'blocking')),
		body       TEXT NOT NULL,
		created_at TEXT NOT NULL,
		read_at    TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX messages_inbox ON messages(run_id, recipient, read_at);
	CREATE TABLE tasks (
		id         INTEGER PRIMARY KEY,
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		ticket_key TEXT NOT NULL,
		title      TEXT NOT NULL,
		owner      TEXT NOT NULL,
		state      TEXT NOT NULL,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);
	CREATE INDEX tasks_run ON tasks(run_id);
	CREATE TABLE surfaces (
		run_id   INTEGER NOT NULL REFERENCES runs(id),
		name     TEXT NOT NULL,
		paths    TEXT NOT NULL,
		contract TEXT NOT NULL,
		owner    TEXT NOT NULL,
		additive INTEGER NOT NULL,
		PRIMARY KEY (run_id, name)
	);
	CREATE TABLE leases (
		id         INTEGER PRIMARY KEY,
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		surface    TEXT NOT NULL,
		ticket_key TEXT NOT NULL,
		state      TEXT NOT NULL CHECK (state IN ('requested', 'granted', 'refused', 'released')),
		reason     TEXT NOT NULL,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		FOREIGN KEY (run_id, surface) REFERENCES surfaces(run_id, name)
	);
	CREATE INDEX leases_run ON leases(run_id, surface);
	CREATE TABLE contracts (
		run_id         INTEGER NOT NULL REFERENCES runs(id),
		surface        TEXT NOT NULL,
		frozen_version INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (run_id, surface),
		FOREIGN KEY (run_id, surface) REFERENCES surfaces(run_id, name)
	);
	CREATE TABLE contract_versions (
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		surface    TEXT NOT NULL,
		version    INTEGER NOT NULL,
		author     TEXT NOT NULL,
		body       TEXT NOT NULL,
		created_at TEXT NOT NULL,
		frozen_at  TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (run_id, surface, version),
		FOREIGN KEY (run_id, surface) REFERENCES contracts(run_id, surface)
	);
	CREATE TABLE decisions (
		id         INTEGER PRIMARY KEY,
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		question   TEXT NOT NULL,
		answer     TEXT NOT NULL,
		reason     TEXT NOT NULL,
		tickets    TEXT NOT NULL,
		created_at TEXT NOT NULL
	);
	CREATE INDEX decisions_run ON decisions(run_id);
	CREATE TABLE events (
		id         INTEGER PRIMARY KEY,
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		kind       TEXT NOT NULL,
		subject    TEXT NOT NULL,
		body       TEXT NOT NULL,
		created_at TEXT NOT NULL
	);
	CREATE INDEX events_run ON events(run_id, id);`,
	// 6: records kept per repo. Runs name their repo, so decisions and frozen
	// contracts can be read across a repo's runs (docs/design.md, Data and
	// cleanup). Sessions are keyed by run and id: a parked agent resumed in a
	// later run keeps one record per run, instead of the later run taking the
	// earlier one's record.
	`ALTER TABLE runs ADD COLUMN repo TEXT NOT NULL DEFAULT '';
	CREATE TABLE sessions_by_run (
		id         TEXT NOT NULL,
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		ticket_key TEXT NOT NULL,
		role       TEXT NOT NULL,
		runtime    TEXT NOT NULL,
		created_at TEXT NOT NULL,
		PRIMARY KEY (run_id, id)
	);
	INSERT INTO sessions_by_run (id, run_id, ticket_key, role, runtime, created_at)
		SELECT id, run_id, ticket_key, role, runtime, created_at FROM sessions;
	DROP TABLE sessions;
	ALTER TABLE sessions_by_run RENAME TO sessions;
	CREATE INDEX sessions_run ON sessions(run_id);`,
	// 7: the tokens the conductor issues each agent's hub. Only a token's
	// hash is kept, so reading the store does not hand out a role.
	`CREATE TABLE hub_tokens (
		hash       TEXT PRIMARY KEY,
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		role       TEXT NOT NULL,
		agent      TEXT NOT NULL,
		ticket_key TEXT NOT NULL,
		created_at TEXT NOT NULL,
		revoked_at TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX hub_tokens_run ON hub_tokens(run_id);`,
	// 8: when a hook handed each message to its agent mid-turn. Delivery is
	// kept apart from reading, because a blocking message counts as handled
	// only once the agent acknowledges it.
	`ALTER TABLE messages ADD COLUMN delivered_at TEXT NOT NULL DEFAULT '';`,
	// 9: one subject's events of a few kinds, such as an agent's Stop hook
	// events, without scanning every event in the run.
	`CREATE INDEX events_subject ON events(run_id, subject, kind, id);`,
	// 10: the contract handshake. Which tickets produce or consume each
	// surface, so consumers wait for a frozen contract; and the pauses a new
	// contract version puts on its consumers, each lifted when the agent
	// acknowledges the blocking message that carries the difference.
	`CREATE TABLE ticket_surfaces (
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		ticket_key TEXT NOT NULL,
		surface    TEXT NOT NULL,
		relation   TEXT NOT NULL CHECK (relation IN ('produces', 'consumes')),
		PRIMARY KEY (run_id, ticket_key, surface, relation),
		FOREIGN KEY (run_id, surface) REFERENCES surfaces(run_id, name)
	);
	CREATE TABLE contract_pauses (
		run_id       INTEGER NOT NULL REFERENCES runs(id),
		message_id   INTEGER NOT NULL REFERENCES messages(id),
		ticket_key   TEXT NOT NULL,
		surface      TEXT NOT NULL,
		from_version INTEGER NOT NULL,
		to_version   INTEGER NOT NULL,
		PRIMARY KEY (run_id, message_id),
		FOREIGN KEY (run_id, surface) REFERENCES surfaces(run_id, name)
	);
	CREATE INDEX contract_pauses_ticket ON contract_pauses(run_id, ticket_key);`,
	// 11: the architect's plan for a run, kept whole so afm plan --show
	// prints exactly what a person approves. A run builds only once its plan
	// is approved.
	`CREATE TABLE plans (
		run_id      INTEGER NOT NULL PRIMARY KEY REFERENCES runs(id),
		body        TEXT NOT NULL,
		created_at  TEXT NOT NULL,
		approved_by TEXT NOT NULL DEFAULT '',
		approved_at TEXT NOT NULL DEFAULT ''
	);`,
	// 12: a proposed contract version the architect refused, and why, so a
	// proposal is either frozen, refused or still waiting for a decision.
	`ALTER TABLE contract_versions ADD COLUMN refused_at TEXT NOT NULL DEFAULT '';
	ALTER TABLE contract_versions ADD COLUMN refused_reason TEXT NOT NULL DEFAULT '';`,
	// 13: what each agent turn cost, as its runtime reported it, so afm
	// report can show it by ticket instead of someone reading transcripts.
	`CREATE TABLE turn_usage (
		id                 INTEGER PRIMARY KEY,
		run_id             INTEGER NOT NULL REFERENCES runs(id),
		role               TEXT NOT NULL,
		agent              TEXT NOT NULL,
		ticket_key         TEXT NOT NULL,
		input_tokens       INTEGER NOT NULL,
		cache_write_tokens INTEGER NOT NULL,
		cache_read_tokens  INTEGER NOT NULL,
		output_tokens      INTEGER NOT NULL,
		cost_usd           REAL NOT NULL,
		created_at         TEXT NOT NULL
	);
	CREATE INDEX turn_usage_ticket ON turn_usage(run_id, ticket_key, role);`,
	// 14: a builder's request to change a frozen contract, and the
	// architect's decision on it (docs/design.md, Changing a frozen
	// contract).
	`CREATE TABLE contract_changes (
		id           INTEGER PRIMARY KEY,
		run_id       INTEGER NOT NULL REFERENCES runs(id),
		surface      TEXT NOT NULL,
		ticket_key   TEXT NOT NULL,
		agent        TEXT NOT NULL,
		from_version INTEGER NOT NULL,
		change       TEXT NOT NULL,
		reason       TEXT NOT NULL,
		state        TEXT NOT NULL CHECK (state IN ('requested', 'accepted', 'refused')),
		decision     TEXT NOT NULL DEFAULT '',
		to_version   INTEGER NOT NULL DEFAULT 0,
		created_at   TEXT NOT NULL,
		decided_at   TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX contract_changes_state ON contract_changes(run_id, state);`,
	// 15: when a stalled ticket was given a new builder, so the
	// once-per-ticket retry limit holds in a later run too.
	`ALTER TABLE tickets ADD COLUMN retried_at TEXT NOT NULL DEFAULT '';`,
	// 16: the migration ids the DB agent gave tickets with their lease on
	// the migrations surface. The key keeps one id to one ticket in a run,
	// so two branches never claim one version.
	`CREATE TABLE migration_ids (
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		migration  TEXT NOT NULL,
		ticket_key TEXT NOT NULL,
		lease_id   INTEGER NOT NULL REFERENCES leases(id),
		created_at TEXT NOT NULL,
		PRIMARY KEY (run_id, migration)
	);`,
	// 17: what a UI shows (docs/design.md, API first, UI later). Agent events
	// and turns name their session, so a session's output and usage are read
	// apart from the agent's other sessions; the server's log lines are kept
	// per run; and projects keep named run options.
	`ALTER TABLE events ADD COLUMN session_id TEXT NOT NULL DEFAULT '';
	CREATE INDEX events_session ON events(session_id, id);
	ALTER TABLE turn_usage ADD COLUMN session_id TEXT NOT NULL DEFAULT '';
	CREATE INDEX turn_usage_session ON turn_usage(run_id, session_id);
	CREATE TABLE logs (
		id         INTEGER PRIMARY KEY,
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		level      TEXT NOT NULL,
		message    TEXT NOT NULL,
		attrs      TEXT NOT NULL,
		created_at TEXT NOT NULL
	);
	CREATE INDEX logs_run ON logs(run_id, id);
	CREATE TABLE projects (
		name       TEXT PRIMARY KEY,
		pack       TEXT NOT NULL,
		options    TEXT NOT NULL,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		updated_by TEXT NOT NULL DEFAULT ''
	);`,
	// 18: a project's version, so a change worked out from a stale read is
	// refused rather than undoing another, and the history of its changes.
	`ALTER TABLE projects ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
	CREATE TABLE project_changes (
		id         INTEGER PRIMARY KEY,
		project    TEXT NOT NULL REFERENCES projects(name),
		changed_by TEXT NOT NULL,
		changes    TEXT NOT NULL,
		created_at TEXT NOT NULL
	);
	CREATE INDEX project_changes_project ON project_changes(project, id);`,
	// 19: the tool patterns a run adds to its builder's, one per line, kept
	// with the plan a person approves.
	`ALTER TABLE runs ADD COLUMN builder_allow TEXT NOT NULL DEFAULT '';`,
	// 20: the base branch a run builds on, for the run board header.
	`ALTER TABLE runs ADD COLUMN base TEXT NOT NULL DEFAULT '';`,
	// 21: the plan usage limits a run enforces, for the resources page.
	`ALTER TABLE runs ADD COLUMN usage_max REAL NOT NULL DEFAULT 0;
	ALTER TABLE runs ADD COLUMN weekly_cap REAL NOT NULL DEFAULT 0;`,
	// 22: what kind of request each decision ruled on, for the Decisions
	// page. Older decisions take theirs from the question the conductor
	// wrote; any other question is other. Migration id 22 was granted by
	// the DB agent, after the one before it, 21.
	`ALTER TABLE decisions ADD COLUMN kind TEXT NOT NULL DEFAULT 'other';
	UPDATE decisions SET kind = 'lease' WHERE question LIKE 'Grant or refuse %''s claim on %';
	UPDATE decisions SET kind = 'contract' WHERE question LIKE 'Freeze or refuse the % contract v%';
	UPDATE decisions SET kind = 'change' WHERE question LIKE 'Accept or refuse %''s request % to change the % contract v%';
	UPDATE decisions SET kind = 'stall' WHERE question LIKE '% stalled. Retry it with a new builder, split it, or hold it for a person?';
	UPDATE decisions SET kind = 'schema' WHERE question LIKE 'May % push its change to %?';
	UPDATE decisions SET kind = 'plan' WHERE question = 'Which shared surfaces does this repo have for these tickets?';`,
	// 23: a person's request to resume a held ticket, with a note for its
	// builder, kept until a later run of the repo takes it.
	`CREATE TABLE resumes (
		id           INTEGER PRIMARY KEY,
		run_id       INTEGER NOT NULL REFERENCES runs(id),
		ticket_key   TEXT NOT NULL,
		requested_by TEXT NOT NULL,
		note         TEXT NOT NULL,
		reason       TEXT NOT NULL,
		waits        TEXT NOT NULL,
		session_id   TEXT NOT NULL,
		ref          TEXT NOT NULL,
		created_at   TEXT NOT NULL,
		taken_by     INTEGER NOT NULL DEFAULT 0,
		taken_at     TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX resumes_ticket ON resumes(ticket_key, taken_by);`,
	// 24: the earlier run and lease a lease was carried from, when a ticket
	// held or stalled there starts again in a later run of the repo.
	`ALTER TABLE leases ADD COLUMN carried_run INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE leases ADD COLUMN carried_from INTEGER NOT NULL DEFAULT 0;
	CREATE INDEX leases_ticket ON leases(ticket_key, run_id);`,
	// 25: why a ticket not yet started waits, in words, so a run lists every
	// planned ticket from its start.
	`ALTER TABLE tickets ADD COLUMN waits TEXT NOT NULL DEFAULT '';`,
	// 26: decisions the architect or the DB agent put to a person, with the
	// options it saw, the one a person chose, and the tracker's question
	// ticket once one is filed.
	`CREATE TABLE person_decisions (
		id          INTEGER PRIMARY KEY,
		run_id      INTEGER NOT NULL REFERENCES runs(id),
		asker       TEXT NOT NULL,
		question    TEXT NOT NULL,
		tickets     TEXT NOT NULL,
		hold        TEXT NOT NULL,
		options     TEXT NOT NULL,
		recommended INTEGER NOT NULL,
		reason      TEXT NOT NULL,
		state       TEXT NOT NULL,
		answer      INTEGER NOT NULL DEFAULT 0,
		note        TEXT NOT NULL DEFAULT '',
		answered_by TEXT NOT NULL DEFAULT '',
		answered_at TEXT NOT NULL DEFAULT '',
		tracker_key TEXT NOT NULL DEFAULT '',
		tracker_url TEXT NOT NULL DEFAULT '',
		created_at  TEXT NOT NULL
	);
	CREATE INDEX person_decisions_state ON person_decisions(state, run_id);`,
	// 27: when an answered decision was applied to its tickets, contracts
	// and held work; empty until it is.
	`ALTER TABLE person_decisions ADD COLUMN applied_at TEXT NOT NULL DEFAULT '';`,
	// 28: a resume that is a tester's QA bounce: which bounce of the ticket
	// it is and the merged pull request sent back; 0 for a person's resume.
	`ALTER TABLE resumes ADD COLUMN round INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE resumes ADD COLUMN pr INTEGER NOT NULL DEFAULT 0;`,
	// 29: the largest ticket stack measured for each GitHub repo, by stack
	// tries and runs, which the capacity checks plan for. Like projects it
	// belongs to no run.
	`CREATE TABLE stack_peaks (
		repo        TEXT PRIMARY KEY,
		peak_bytes  INTEGER NOT NULL,
		measured_at TEXT NOT NULL
	);`,
	// 30: requirements documents taken in, one row a version, and their
	// clauses in document order. Like projects they belong to no run.
	`CREATE TABLE intake_docs (
		id         INTEGER PRIMARY KEY,
		name       TEXT NOT NULL,
		version    TEXT NOT NULL,
		epic       TEXT NOT NULL,
		format     TEXT NOT NULL,
		text       TEXT NOT NULL,
		created_by TEXT NOT NULL,
		created_at TEXT NOT NULL,
		UNIQUE (name, version)
	);
	CREATE TABLE intake_clauses (
		doc_id      INTEGER NOT NULL REFERENCES intake_docs(id),
		seq         INTEGER NOT NULL,
		clause_id   TEXT NOT NULL,
		requirement TEXT NOT NULL,
		sentence    INTEGER NOT NULL,
		label       TEXT NOT NULL,
		text        TEXT NOT NULL,
		PRIMARY KEY (doc_id, seq)
	);
	CREATE INDEX intake_clauses_id ON intake_clauses(clause_id);`,
	// 31: the version a document's delta was taken from; the clause ledger,
	// what carries each clause (a ticket, or nothing to build or deferred
	// with a reason and no ticket); and the changes a delta proposes.
	`ALTER TABLE intake_docs ADD COLUMN delta_from TEXT NOT NULL DEFAULT '';
	CREATE TABLE intake_ledger (
		clause_id TEXT NOT NULL,
		ticket    TEXT NOT NULL,
		state     TEXT NOT NULL,
		reason    TEXT NOT NULL,
		PRIMARY KEY (clause_id, ticket)
	);
	CREATE INDEX intake_ledger_ticket ON intake_ledger(ticket);
	CREATE TABLE intake_proposals (
		id         INTEGER PRIMARY KEY,
		doc_id     INTEGER NOT NULL REFERENCES intake_docs(id),
		kind       TEXT NOT NULL,
		ticket     TEXT NOT NULL,
		old_clause TEXT NOT NULL,
		new_clause TEXT NOT NULL,
		old_text   TEXT NOT NULL,
		new_text   TEXT NOT NULL,
		state      TEXT NOT NULL,
		decided_by TEXT NOT NULL DEFAULT '',
		decided_at TEXT NOT NULL DEFAULT ''
	);`,
	// 32: an intake review's questions are decisions for a person with no
	// run, so run_id may be NULL; each keeps its intake, the clauses it is
	// about and the owner who answers it. Every decision has a run or an
	// intake, never both or neither. SQLite cannot relax a column, so
	// the table is rebuilt; nothing references it. An intake records when
	// it was reviewed, so review runs once and drafting waits on its answers.
	`CREATE TABLE person_decisions_new (
		id          INTEGER PRIMARY KEY,
		run_id      INTEGER REFERENCES runs(id),
		asker       TEXT NOT NULL,
		question    TEXT NOT NULL,
		tickets     TEXT NOT NULL,
		hold        TEXT NOT NULL,
		options     TEXT NOT NULL,
		recommended INTEGER NOT NULL,
		reason      TEXT NOT NULL,
		state       TEXT NOT NULL,
		answer      INTEGER NOT NULL DEFAULT 0,
		note        TEXT NOT NULL DEFAULT '',
		answered_by TEXT NOT NULL DEFAULT '',
		answered_at TEXT NOT NULL DEFAULT '',
		tracker_key TEXT NOT NULL DEFAULT '',
		tracker_url TEXT NOT NULL DEFAULT '',
		created_at  TEXT NOT NULL,
		applied_at  TEXT NOT NULL DEFAULT '',
		intake_id   INTEGER REFERENCES intake_docs(id),
		clauses     TEXT NOT NULL DEFAULT '[]',
		owner       TEXT NOT NULL DEFAULT '',
		CHECK ((run_id IS NULL) != (intake_id IS NULL))
	);
	INSERT INTO person_decisions_new (id, run_id, asker, question, tickets, hold, options, recommended, reason, state,
		answer, note, answered_by, answered_at, tracker_key, tracker_url, created_at, applied_at)
	SELECT id, run_id, asker, question, tickets, hold, options, recommended, reason, state,
		answer, note, answered_by, answered_at, tracker_key, tracker_url, created_at, applied_at FROM person_decisions;
	DROP TABLE person_decisions;
	ALTER TABLE person_decisions_new RENAME TO person_decisions;
	CREATE INDEX person_decisions_state ON person_decisions(state, run_id);
	CREATE INDEX person_decisions_intake ON person_decisions(intake_id);
	ALTER TABLE intake_docs ADD COLUMN reviewed_at TEXT NOT NULL DEFAULT '';`,
	// 33: an intake's drafted tickets, kept in afm until approved, in the
	// order drafted; the lists are JSON arrays.
	`CREATE TABLE intake_drafts (
		doc_id     INTEGER NOT NULL REFERENCES intake_docs(id),
		seq        INTEGER NOT NULL,
		draft_id   TEXT NOT NULL,
		summary    TEXT NOT NULL,
		kind       TEXT NOT NULL,
		repo       TEXT NOT NULL,
		size       TEXT NOT NULL,
		criteria   TEXT NOT NULL,
		depends_on TEXT NOT NULL,
		clauses    TEXT NOT NULL,
		PRIMARY KEY (doc_id, seq),
		UNIQUE (doc_id, draft_id)
	);`,
	// 34: where each draft is on its way to the tracker: waiting for a
	// person (draft), approved, dropped, created, or held when its read-back
	// failed; once created, its ticket and URL, and why it is held; and who
	// last decided on it. Drafts kept before this wait for a person.
	`ALTER TABLE intake_drafts ADD COLUMN state TEXT NOT NULL DEFAULT 'draft';
	ALTER TABLE intake_drafts ADD COLUMN ticket TEXT NOT NULL DEFAULT '';
	ALTER TABLE intake_drafts ADD COLUMN url TEXT NOT NULL DEFAULT '';
	ALTER TABLE intake_drafts ADD COLUMN problem TEXT NOT NULL DEFAULT '';
	ALTER TABLE intake_drafts ADD COLUMN decided_by TEXT NOT NULL DEFAULT '';`,
	// 35: an answer given on a decision's tracker ticket that names none of
	// its options, and who gave it, kept for a person to pick from.
	`ALTER TABLE person_decisions ADD COLUMN tracker_answer TEXT NOT NULL DEFAULT '';
	ALTER TABLE person_decisions ADD COLUMN tracker_answer_by TEXT NOT NULL DEFAULT '';`,
	// 36: the stage an intake's agents are at (reviewing, drafting, or
	// failed with its error), with when it started, and the intake's own
	// event stream: an intake belongs to no run, so its agents' progress
	// cannot go in the runs' events.
	`ALTER TABLE intake_docs ADD COLUMN stage TEXT NOT NULL DEFAULT '';
	ALTER TABLE intake_docs ADD COLUMN stage_at TEXT NOT NULL DEFAULT '';
	ALTER TABLE intake_docs ADD COLUMN stage_error TEXT NOT NULL DEFAULT '';
	CREATE TABLE intake_events (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		doc_id     INTEGER NOT NULL REFERENCES intake_docs(id),
		kind       TEXT NOT NULL,
		subject    TEXT NOT NULL,
		body       TEXT NOT NULL,
		created_at TEXT NOT NULL
	);
	CREATE INDEX intake_events_doc ON intake_events(doc_id, id);`,
	// 37: requirements documents afm follows in a git repository, how
	// their last read went, and each new version a read took in, for the
	// inbox.
	`CREATE TABLE intake_follows (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		path        TEXT NOT NULL,
		name        TEXT NOT NULL UNIQUE,
		epic        TEXT NOT NULL,
		format      TEXT NOT NULL,
		repo        TEXT NOT NULL,
		created_by  TEXT NOT NULL,
		created_at  TEXT NOT NULL,
		read_at     TEXT NOT NULL DEFAULT '',
		checked_at  TEXT NOT NULL DEFAULT '',
		error       TEXT NOT NULL DEFAULT '',
		unversioned TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE intake_follow_news (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		follow_id  INTEGER NOT NULL REFERENCES intake_follows(id),
		doc_id     INTEGER NOT NULL REFERENCES intake_docs(id),
		created_at TEXT NOT NULL
	);`,
	// 38: the repo an intake is reviewed and drafted against, a folder on
	// the server's machine, so drafting again need not be told it.
	`ALTER TABLE intake_docs ADD COLUMN repo TEXT NOT NULL DEFAULT '';`,
	// 39: a run holds a set of repos and each ticket is built in one, so a
	// run's tickets can span repos. Existing tickets take their run's one
	// repo; existing runs get no rows and read back as their one repo.
	`CREATE TABLE run_repos (
		run_id    INTEGER NOT NULL REFERENCES runs(id),
		seq       INTEGER NOT NULL,
		repo      TEXT NOT NULL,
		dir       TEXT NOT NULL,
		remote    TEXT NOT NULL,
		base      TEXT NOT NULL,
		worktrees TEXT NOT NULL,
		PRIMARY KEY (run_id, seq)
	);
	CREATE INDEX run_repos_repo ON run_repos(repo);
	ALTER TABLE tickets ADD COLUMN repo TEXT NOT NULL DEFAULT '';
	UPDATE tickets SET repo = COALESCE((SELECT r.repo FROM runs r WHERE r.id = tickets.run_id), '');`,
	// 40: held for a surface-table rebuild, which was written on top
	// of 39 at the same time as 41, so the number never means two changes.
	// It does nothing. When that rebuild merges, it replaces this entry
	// only if no release has shipped it; otherwise the rebuild goes at the end.
	`SELECT 1;`,
	// 41: a followed document is an epic's: whether its changes are applied
	// without asking, and when following stopped, with why.
	`ALTER TABLE intake_follows ADD COLUMN auto_apply INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE intake_follows ADD COLUMN stopped_at TEXT NOT NULL DEFAULT '';
	ALTER TABLE intake_follows ADD COLUMN stop_reason TEXT NOT NULL DEFAULT '';`,
	// 42: the surface-table rebuild, at the end because a release shipped 40 as held.
	// A surface belongs to a repo, so two repos in one run may each have a
	// surface of one name (each its own migrations). Every table naming a
	// surface keys it by (repo, name), and migration ids are kept per repo.
	// SQLite cannot change a key, so the tables are rebuilt: the old ones are
	// renamed first, which points their references at the old names, and
	// dropped children first once their rows are copied. Existing rows take
	// their run's one repo.
	`DROP INDEX leases_run;
	DROP INDEX leases_ticket;
	DROP INDEX contract_pauses_ticket;
	ALTER TABLE surfaces RENAME TO surfaces_old;
	ALTER TABLE leases RENAME TO leases_old;
	ALTER TABLE contracts RENAME TO contracts_old;
	ALTER TABLE contract_versions RENAME TO contract_versions_old;
	ALTER TABLE ticket_surfaces RENAME TO ticket_surfaces_old;
	ALTER TABLE contract_pauses RENAME TO contract_pauses_old;
	ALTER TABLE migration_ids RENAME TO migration_ids_old;
	CREATE TABLE surfaces (
		run_id   INTEGER NOT NULL REFERENCES runs(id),
		repo     TEXT NOT NULL,
		name     TEXT NOT NULL,
		paths    TEXT NOT NULL,
		contract TEXT NOT NULL,
		owner    TEXT NOT NULL,
		additive INTEGER NOT NULL,
		PRIMARY KEY (run_id, repo, name)
	);
	CREATE TABLE leases (
		id           INTEGER PRIMARY KEY,
		run_id       INTEGER NOT NULL REFERENCES runs(id),
		repo         TEXT NOT NULL,
		surface      TEXT NOT NULL,
		ticket_key   TEXT NOT NULL,
		state        TEXT NOT NULL CHECK (state IN ('requested', 'granted', 'refused', 'released')),
		reason       TEXT NOT NULL,
		created_at   TEXT NOT NULL,
		updated_at   TEXT NOT NULL,
		carried_run  INTEGER NOT NULL DEFAULT 0,
		carried_from INTEGER NOT NULL DEFAULT 0,
		FOREIGN KEY (run_id, repo, surface) REFERENCES surfaces(run_id, repo, name)
	);
	CREATE TABLE contracts (
		run_id         INTEGER NOT NULL REFERENCES runs(id),
		repo           TEXT NOT NULL,
		surface        TEXT NOT NULL,
		frozen_version INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (run_id, repo, surface),
		FOREIGN KEY (run_id, repo, surface) REFERENCES surfaces(run_id, repo, name)
	);
	CREATE TABLE contract_versions (
		run_id         INTEGER NOT NULL REFERENCES runs(id),
		repo           TEXT NOT NULL,
		surface        TEXT NOT NULL,
		version        INTEGER NOT NULL,
		author         TEXT NOT NULL,
		body           TEXT NOT NULL,
		created_at     TEXT NOT NULL,
		frozen_at      TEXT NOT NULL DEFAULT '',
		refused_at     TEXT NOT NULL DEFAULT '',
		refused_reason TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (run_id, repo, surface, version),
		FOREIGN KEY (run_id, repo, surface) REFERENCES contracts(run_id, repo, surface)
	);
	CREATE TABLE ticket_surfaces (
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		ticket_key TEXT NOT NULL,
		repo       TEXT NOT NULL,
		surface    TEXT NOT NULL,
		relation   TEXT NOT NULL CHECK (relation IN ('produces', 'consumes')),
		PRIMARY KEY (run_id, ticket_key, repo, surface, relation),
		FOREIGN KEY (run_id, repo, surface) REFERENCES surfaces(run_id, repo, name)
	);
	CREATE TABLE contract_pauses (
		run_id       INTEGER NOT NULL REFERENCES runs(id),
		message_id   INTEGER NOT NULL REFERENCES messages(id),
		ticket_key   TEXT NOT NULL,
		repo         TEXT NOT NULL,
		surface      TEXT NOT NULL,
		from_version INTEGER NOT NULL,
		to_version   INTEGER NOT NULL,
		PRIMARY KEY (run_id, message_id),
		FOREIGN KEY (run_id, repo, surface) REFERENCES surfaces(run_id, repo, name)
	);
	CREATE TABLE migration_ids (
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		repo       TEXT NOT NULL,
		migration  TEXT NOT NULL,
		ticket_key TEXT NOT NULL,
		lease_id   INTEGER NOT NULL REFERENCES leases(id),
		created_at TEXT NOT NULL,
		PRIMARY KEY (run_id, repo, migration)
	);
	INSERT INTO surfaces (run_id, repo, name, paths, contract, owner, additive)
		SELECT o.run_id, r.repo, o.name, o.paths, o.contract, o.owner, o.additive FROM surfaces_old o JOIN runs r ON r.id = o.run_id;
	INSERT INTO leases (id, run_id, repo, surface, ticket_key, state, reason, created_at, updated_at, carried_run, carried_from)
		SELECT o.id, o.run_id, r.repo, o.surface, o.ticket_key, o.state, o.reason, o.created_at, o.updated_at, o.carried_run, o.carried_from
		FROM leases_old o JOIN runs r ON r.id = o.run_id;
	INSERT INTO contracts (run_id, repo, surface, frozen_version)
		SELECT o.run_id, r.repo, o.surface, o.frozen_version FROM contracts_old o JOIN runs r ON r.id = o.run_id;
	INSERT INTO contract_versions (run_id, repo, surface, version, author, body, created_at, frozen_at, refused_at, refused_reason)
		SELECT o.run_id, r.repo, o.surface, o.version, o.author, o.body, o.created_at, o.frozen_at, o.refused_at, o.refused_reason
		FROM contract_versions_old o JOIN runs r ON r.id = o.run_id;
	INSERT INTO ticket_surfaces (run_id, ticket_key, repo, surface, relation)
		SELECT o.run_id, o.ticket_key, r.repo, o.surface, o.relation FROM ticket_surfaces_old o JOIN runs r ON r.id = o.run_id;
	INSERT INTO contract_pauses (run_id, message_id, ticket_key, repo, surface, from_version, to_version)
		SELECT o.run_id, o.message_id, o.ticket_key, r.repo, o.surface, o.from_version, o.to_version
		FROM contract_pauses_old o JOIN runs r ON r.id = o.run_id;
	INSERT INTO migration_ids (run_id, repo, migration, ticket_key, lease_id, created_at)
		SELECT o.run_id, r.repo, o.migration, o.ticket_key, o.lease_id, o.created_at FROM migration_ids_old o JOIN runs r ON r.id = o.run_id;
	DROP TABLE migration_ids_old;
	DROP TABLE contract_pauses_old;
	DROP TABLE ticket_surfaces_old;
	DROP TABLE contract_versions_old;
	DROP TABLE leases_old;
	DROP TABLE contracts_old;
	DROP TABLE surfaces_old;
	CREATE INDEX leases_run ON leases(run_id, repo, surface);
	CREATE INDEX leases_ticket ON leases(ticket_key, run_id);
	CREATE INDEX contract_pauses_ticket ON contract_pauses(run_id, ticket_key);
	ALTER TABLE contract_changes ADD COLUMN repo TEXT NOT NULL DEFAULT '';
	UPDATE contract_changes SET repo = COALESCE((SELECT r.repo FROM runs r WHERE r.id = contract_changes.run_id), '');`,
	// 43: a proposal closed without being applied, dismissed by a person or
	// superseded by a draft or ticket carrying its clause, says why.
	`ALTER TABLE intake_proposals ADD COLUMN reason TEXT NOT NULL DEFAULT '';`,
	// 44: the project and options an epic's builds run with, kept the first
	// time a person starts building it from its page.
	`CREATE TABLE epic_builds (
		epic       TEXT PRIMARY KEY,
		project    TEXT NOT NULL,
		builders   INTEGER NOT NULL DEFAULT 0,
		usage_max  REAL NOT NULL DEFAULT 0,
		weekly_cap REAL NOT NULL DEFAULT 0,
		set_by     TEXT NOT NULL DEFAULT '',
		set_at     TEXT NOT NULL
	);`,
	// 45: an epic started from tickets that exist already, whose first
	// version is their baseline, and where each such ticket's criteria
	// were found.
	`ALTER TABLE intake_follows ADD COLUMN existing INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE intake_drafts ADD COLUMN criteria_source TEXT NOT NULL DEFAULT '';`,
	// 46: whether an existing ticket's clauses are settled, so linking it
	// is tried again at each read until the drafting agent answers.
	`ALTER TABLE intake_drafts ADD COLUMN linked INTEGER NOT NULL DEFAULT 0;`,
	// 47: a person sending a ticket's open pull request back to its builder
	// with a note, kept until the run that has it open takes it.
	`CREATE TABLE reworks (
		id           INTEGER PRIMARY KEY,
		run_id       INTEGER NOT NULL REFERENCES runs(id),
		ticket_key   TEXT NOT NULL,
		requested_by TEXT NOT NULL,
		note         TEXT NOT NULL,
		pr           INTEGER NOT NULL,
		created_at   TEXT NOT NULL,
		taken_at     TEXT NOT NULL DEFAULT '',
		outcome      TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX reworks_run ON reworks(run_id, taken_at);`,
	// 48: the run options a plan made with afm plan starts its run with
	// once a person approves it, and whether approving only approves.
	`CREATE TABLE plan_starts (
		run_id       INTEGER NOT NULL PRIMARY KEY REFERENCES runs(id),
		options      TEXT NOT NULL,
		approve_only INTEGER NOT NULL DEFAULT 0
	);`,
	// 49: the options each run started with, so a stopped run can be
	// continued, and whether the server continues it when it next starts.
	`CREATE TABLE run_starts (
		run_id          INTEGER NOT NULL PRIMARY KEY REFERENCES runs(id),
		options         TEXT NOT NULL,
		on_server_start INTEGER NOT NULL DEFAULT 0
	);`,
	// 50: held tickets cleared from the inbox, superseded by a newer
	// attempt or dismissed by a person, once per ticket in a run.
	`CREATE TABLE held_clears (
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		ticket_key TEXT NOT NULL,
		kind       TEXT NOT NULL,
		reason     TEXT NOT NULL,
		cleared_by TEXT NOT NULL,
		created_at TEXT NOT NULL,
		PRIMARY KEY (run_id, ticket_key)
	);`,
	// 51: what each ticket's pull request waits on a person for and since
	// when, whom afm asked to review it, and whether the webhook was told.
	`CREATE TABLE pr_waits (
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		ticket_key TEXT NOT NULL,
		pr         INTEGER NOT NULL,
		kind       TEXT NOT NULL,
		waits      TEXT NOT NULL,
		since      TEXT NOT NULL,
		notified   INTEGER NOT NULL DEFAULT 0,
		asked      TEXT NOT NULL DEFAULT '',
		asked_at   TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (run_id, ticket_key)
	);`,
	// 52: an epic built from each repo's own kept project, rather than one
	// project holding them all: which project each repo takes, as JSON.
	`ALTER TABLE epic_builds ADD COLUMN repos TEXT NOT NULL DEFAULT '';`,
	// 53: each ticket's epic as the tracker last reported it, "" for none,
	// so Home groups runs planned before plans named it without asking
	// the tracker on every load.
	`CREATE TABLE ticket_epics (
		ticket_key TEXT NOT NULL PRIMARY KEY,
		epic       TEXT NOT NULL,
		read_at    TEXT NOT NULL
	);`,
	// 54: the head commit a pull request's wait was noted on, so a push
	// starts the wait anew and the webhook is told of it again.
	`ALTER TABLE pr_waits ADD COLUMN head TEXT NOT NULL DEFAULT '';`,
	// 55: each person decision's kind, which says who decides it and so
	// whether it is filed in the tracker. Those filed before are product
	// decisions, but for a builder's ticket requests, which their asker names.
	`ALTER TABLE person_decisions ADD COLUMN kind TEXT NOT NULL DEFAULT 'product';
	UPDATE person_decisions SET kind = 'ticket-request' WHERE asker = 'ticket-request';`,
	// 56: what GitHub said of a waiting pull request when its wait was
	// noted (its review decision, whose approvals were dismissed, its
	// title and link), so the inbox and the epic page answer from the store.
	`ALTER TABLE pr_waits ADD COLUMN review TEXT NOT NULL DEFAULT '';
	ALTER TABLE pr_waits ADD COLUMN dismissed TEXT NOT NULL DEFAULT '';
	ALTER TABLE pr_waits ADD COLUMN title TEXT NOT NULL DEFAULT '';
	ALTER TABLE pr_waits ADD COLUMN url TEXT NOT NULL DEFAULT '';`,
	// 57: how filing each decision's question in the tracker went: the
	// failed tries, when the next may run, and the last error, or a note
	// on a ticket kept that read back otherwise.
	`ALTER TABLE person_decisions ADD COLUMN tracker_attempts INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE person_decisions ADD COLUMN tracker_retry_at TEXT NOT NULL DEFAULT '';
	ALTER TABLE person_decisions ADD COLUMN tracker_error TEXT NOT NULL DEFAULT '';`,
	// 58: a decision's one-line question, the requirement it would change
	// and whether only the product owner can decide it, which together say
	// whether it is filed in the tracker, and why its ticket was filed.
	`ALTER TABLE person_decisions ADD COLUMN title TEXT NOT NULL DEFAULT '';
	ALTER TABLE person_decisions ADD COLUMN requirement TEXT NOT NULL DEFAULT '';
	ALTER TABLE person_decisions ADD COLUMN only_product_owner INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE person_decisions ADD COLUMN tracker_because TEXT NOT NULL DEFAULT '';`,
	// 59: the tracker changes a decision's options make, applied in
	// conductor code once one is chosen, and why applying the last answer
	// failed, which reopened it.
	`ALTER TABLE person_decisions ADD COLUMN actions TEXT NOT NULL DEFAULT '[]';
	ALTER TABLE person_decisions ADD COLUMN apply_error TEXT NOT NULL DEFAULT '';`,
	// 60: the builder each ticket has running now, at most one, with its
	// session, worktree and process and the afm process that started it,
	// so a second start is refused and a restart can stop one an earlier
	// afm left behind.
	`CREATE TABLE builders (
		ticket_key TEXT NOT NULL PRIMARY KEY,
		holder     TEXT NOT NULL,
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		session    TEXT NOT NULL DEFAULT '',
		dir        TEXT NOT NULL DEFAULT '',
		pid        INTEGER NOT NULL DEFAULT 0,
		conductor  INTEGER NOT NULL DEFAULT 0,
		started_at TEXT NOT NULL
	);`,
	// 61: the process group of each check afm runs on the host, with the
	// directory it runs in and the afm process that started it, so a
	// restart can stop one an earlier afm left running.
	`CREATE TABLE check_groups (
		pgid       INTEGER NOT NULL PRIMARY KEY,
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		dir        TEXT NOT NULL DEFAULT '',
		conductor  INTEGER NOT NULL DEFAULT 0,
		started_at TEXT NOT NULL
	);`,
	// 62: the sections of its pull request's description each ticket's
	// builder wrote, one per heading whatever its case, which afm sets on
	// the next push, and the run that last wrote it.
	`CREATE TABLE pr_sections (
		ticket_key TEXT NOT NULL,
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		heading    TEXT NOT NULL COLLATE NOCASE,
		markdown   TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		PRIMARY KEY (ticket_key, heading)
	);`,
	// 63: who marked a decision's answer applied by hand, and their note,
	// so afm never applies it; and every repo name in one case, its
	// spelling with capitals, as GitHub returns it. A run could hold
	// a repo in lowercase while its tickets named it as GitHub does,
	// so none of its answered decisions was applied. Foreign keys
	// are checked at commit, once surfaces and the rows naming them agree.
	`ALTER TABLE person_decisions ADD COLUMN applied_by TEXT NOT NULL DEFAULT '';
	ALTER TABLE person_decisions ADD COLUMN applied_note TEXT NOT NULL DEFAULT '';
	PRAGMA defer_foreign_keys = ON;
	CREATE TEMP TABLE repo_case AS
		SELECT lower(repo) AS k, repo AS v, MAX(repo <> lower(repo)) AS capitals FROM (
			SELECT repo FROM runs UNION ALL SELECT repo FROM run_repos UNION ALL SELECT repo FROM tickets
			UNION ALL SELECT repo FROM surfaces UNION ALL SELECT repo FROM leases
		) WHERE repo <> '' GROUP BY lower(repo);
	UPDATE runs SET repo = (SELECT v FROM repo_case WHERE k = lower(runs.repo))
		WHERE repo <> (SELECT v FROM repo_case WHERE k = lower(runs.repo));
	UPDATE run_repos SET repo = (SELECT v FROM repo_case WHERE k = lower(run_repos.repo))
		WHERE repo <> (SELECT v FROM repo_case WHERE k = lower(run_repos.repo));
	UPDATE tickets SET repo = (SELECT v FROM repo_case WHERE k = lower(tickets.repo))
		WHERE repo <> (SELECT v FROM repo_case WHERE k = lower(tickets.repo));
	UPDATE OR IGNORE surfaces SET repo = (SELECT v FROM repo_case WHERE k = lower(surfaces.repo))
		WHERE repo <> (SELECT v FROM repo_case WHERE k = lower(surfaces.repo));
	UPDATE leases SET repo = (SELECT v FROM repo_case WHERE k = lower(leases.repo))
		WHERE repo <> (SELECT v FROM repo_case WHERE k = lower(leases.repo));
	UPDATE OR IGNORE contracts SET repo = (SELECT v FROM repo_case WHERE k = lower(contracts.repo))
		WHERE repo <> (SELECT v FROM repo_case WHERE k = lower(contracts.repo));
	UPDATE OR IGNORE contract_versions SET repo = (SELECT v FROM repo_case WHERE k = lower(contract_versions.repo))
		WHERE repo <> (SELECT v FROM repo_case WHERE k = lower(contract_versions.repo));
	UPDATE OR IGNORE ticket_surfaces SET repo = (SELECT v FROM repo_case WHERE k = lower(ticket_surfaces.repo))
		WHERE repo <> (SELECT v FROM repo_case WHERE k = lower(ticket_surfaces.repo));
	UPDATE contract_pauses SET repo = (SELECT v FROM repo_case WHERE k = lower(contract_pauses.repo))
		WHERE repo <> (SELECT v FROM repo_case WHERE k = lower(contract_pauses.repo));
	UPDATE OR IGNORE migration_ids SET repo = (SELECT v FROM repo_case WHERE k = lower(migration_ids.repo))
		WHERE repo <> (SELECT v FROM repo_case WHERE k = lower(migration_ids.repo));
	UPDATE contract_changes SET repo = (SELECT v FROM repo_case WHERE k = lower(contract_changes.repo))
		WHERE repo <> (SELECT v FROM repo_case WHERE k = lower(contract_changes.repo));
	DROP TABLE repo_case;`,
	// 64: each repo's name as GitHub spells it, keyed by the name in
	// lowercase, which every repo name afm writes takes.
	`CREATE TABLE repo_names (
		key  TEXT NOT NULL PRIMARY KEY,
		name TEXT NOT NULL
	);`,
	// 65: whether a waiting pull request was an open draft when its wait was
	// noted, so a run's ticket says why a green draft is still one.
	`ALTER TABLE pr_waits ADD COLUMN draft INTEGER NOT NULL DEFAULT 0;`,
	// 66: each release the server took and when, and when and how each run
	// ended, so a proven server takes only a release a latest server has
	// run without trouble.
	`CREATE TABLE release_takes (
		id       INTEGER PRIMARY KEY,
		version  TEXT NOT NULL,
		taken_at TEXT NOT NULL
	);
	ALTER TABLE runs ADD COLUMN ended_at TEXT NOT NULL DEFAULT '';
	ALTER TABLE runs ADD COLUMN ended_how TEXT NOT NULL DEFAULT '';`,
	// 67: the rest of a drafted ticket as drafting wrote it, in Markdown,
	// and why it depends on each ticket it names, a JSON object by
	// dependency.
	`ALTER TABLE intake_drafts ADD COLUMN description TEXT NOT NULL DEFAULT '';
	ALTER TABLE intake_drafts ADD COLUMN dep_reasons TEXT NOT NULL DEFAULT '{}';`,
	// 68: the run a ticket moved to when a person's resume built it in a
	// new run, 0 when it did not move. A ticket a later run took
	// the resume of, left resumed in a stopped or finished run, moved then.
	`ALTER TABLE tickets ADD COLUMN moved_to INTEGER NOT NULL DEFAULT 0;
	UPDATE tickets SET state = 'moved', waits = '', moved_to = (
		SELECT MAX(x.taken_by) FROM resumes x
		WHERE x.run_id = tickets.run_id AND x.ticket_key = tickets.key AND x.taken_by > tickets.run_id)
	WHERE state = 'resumed'
	  AND (SELECT r.state FROM runs r WHERE r.id = tickets.run_id) IN ('stopped', 'finished')
	  AND EXISTS (SELECT 1 FROM resumes x
		WHERE x.run_id = tickets.run_id AND x.ticket_key = tickets.key AND x.taken_by > tickets.run_id);`,
	// 69: each ticket a plan left out because no kept project holds the repo
	// it needs, for Home to say, until a later plan places it.
	`CREATE TABLE unplaced_tickets (
		ticket_key TEXT NOT NULL PRIMARY KEY,
		repo       TEXT NOT NULL,
		epic       TEXT NOT NULL,
		left_by    TEXT NOT NULL,
		created_at TEXT NOT NULL
	);`,
	// 70: each ticket's failed checks' whole logs from its last CI fix round,
	// which its builder reads more of with the hub's ci_log tool.
	`CREATE TABLE ci_logs (
		ticket_key TEXT NOT NULL,
		check_name TEXT NOT NULL,
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		pr         INTEGER NOT NULL,
		head       TEXT NOT NULL,
		job_id     INTEGER NOT NULL,
		log        TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		PRIMARY KEY (ticket_key, check_name)
	);`,
	// 71: the operator's switches for what afm does without asking, each
	// with who set it and when. One never set is not kept.
	`CREATE TABLE switches (
		name   TEXT NOT NULL PRIMARY KEY,
		on_    INTEGER NOT NULL,
		set_by TEXT NOT NULL,
		set_at TEXT NOT NULL
	);`,
	// 72: worker machines (the foundation of the worker machines feature): each
	// machine that asked to join, what it offers and is allowed, its
	// history, its figures over time, and the ticket leases it holds.
	// Lists are JSON arrays.
	`CREATE TABLE machines (
		id            INTEGER PRIMARY KEY,
		name          TEXT NOT NULL UNIQUE,
		owner         TEXT NOT NULL,
		key_hash      TEXT NOT NULL,
		fingerprint   TEXT NOT NULL,
		state         TEXT NOT NULL,
		servers       TEXT NOT NULL DEFAULT '[]',
		slots_offered INTEGER NOT NULL DEFAULT 0,
		slots_allowed INTEGER NOT NULL DEFAULT 0,
		repos_offered TEXT NOT NULL DEFAULT '[]',
		repos_allowed TEXT NOT NULL DEFAULT '[]',
		hours_offered TEXT NOT NULL DEFAULT '',
		hours_allowed TEXT NOT NULL DEFAULT '',
		afm_version   TEXT NOT NULL DEFAULT '',
		pack_version  TEXT NOT NULL DEFAULT '',
		addresses     TEXT NOT NULL DEFAULT '[]',
		route         TEXT NOT NULL DEFAULT '',
		last_seen     TEXT NOT NULL DEFAULT '',
		created_at    TEXT NOT NULL
	);
	CREATE TABLE machine_history (
		id         INTEGER PRIMARY KEY,
		machine_id INTEGER NOT NULL REFERENCES machines(id),
		by_        TEXT NOT NULL,
		what       TEXT NOT NULL,
		detail     TEXT NOT NULL DEFAULT '',
		at         TEXT NOT NULL
	);
	CREATE INDEX machine_history_by_machine ON machine_history (machine_id, id);
	CREATE TABLE machine_figures (
		id             INTEGER PRIMARY KEY,
		machine_id     INTEGER NOT NULL REFERENCES machines(id),
		at             TEXT NOT NULL,
		slots_busy     INTEGER NOT NULL DEFAULT 0,
		load           REAL NOT NULL DEFAULT 0,
		memory_free_mb INTEGER NOT NULL DEFAULT 0,
		disk_free_mb   INTEGER NOT NULL DEFAULT 0,
		usage          REAL NOT NULL DEFAULT 0,
		round_trip_ms  INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX machine_figures_by_machine ON machine_figures (machine_id, at);
	CREATE TABLE machine_leases (
		id          TEXT NOT NULL PRIMARY KEY,
		run_id      INTEGER NOT NULL REFERENCES runs(id),
		ticket_key  TEXT NOT NULL,
		machine_id  INTEGER NOT NULL REFERENCES machines(id),
		granted_at  TEXT NOT NULL,
		revoked_at  TEXT NOT NULL DEFAULT '',
		revoked_why TEXT NOT NULL DEFAULT ''
	);
	CREATE UNIQUE INDEX machine_leases_live ON machine_leases (ticket_key) WHERE revoked_at = '';`,
	// 73: joining: the conductor's join links, each machine's
	// join request with the checks' figures and afm's recommendation, the
	// join settings, and the join attempts refused.
	`CREATE TABLE join_links (
		id         INTEGER PRIMARY KEY,
		code       TEXT NOT NULL UNIQUE,
		made_by    TEXT NOT NULL,
		made_at    TEXT NOT NULL,
		expires_at TEXT NOT NULL,
		used_at    TEXT NOT NULL DEFAULT '',
		used_by    TEXT NOT NULL DEFAULT '',
		off_at     TEXT NOT NULL DEFAULT '',
		off_by     TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE machine_joins (
		machine_id     INTEGER NOT NULL PRIMARY KEY REFERENCES machines(id),
		request_id     TEXT NOT NULL UNIQUE,
		public_key     TEXT NOT NULL,
		request        TEXT NOT NULL,
		facts          TEXT NOT NULL,
		recommendation TEXT NOT NULL,
		sealed_key     TEXT NOT NULL DEFAULT '',
		asked_at       TEXT NOT NULL
	);
	CREATE TABLE worker_settings (
		id         INTEGER PRIMARY KEY CHECK (id = 1),
		link_hours INTEGER NOT NULL
	);
	CREATE TABLE worker_refusals (
		id     INTEGER PRIMARY KEY,
		at     TEXT NOT NULL,
		who    TEXT NOT NULL,
		what   TEXT NOT NULL,
		detail TEXT NOT NULL DEFAULT ''
	);`,
	// 74: a worker's whole resources report beside its figures, its alerts
	// (low disk, memory or Docker) and its slot suggestions.
	`CREATE TABLE machine_resources (
		id         INTEGER PRIMARY KEY,
		machine_id INTEGER NOT NULL REFERENCES machines(id),
		at         TEXT NOT NULL,
		body       TEXT NOT NULL
	);
	CREATE INDEX machine_resources_by_machine ON machine_resources (machine_id, at);
	CREATE TABLE machine_alerts (
		id         INTEGER PRIMARY KEY,
		machine_id INTEGER NOT NULL REFERENCES machines(id),
		figure     TEXT NOT NULL,
		text       TEXT NOT NULL,
		raised_at  TEXT NOT NULL,
		cleared_at TEXT NOT NULL DEFAULT ''
	);
	CREATE UNIQUE INDEX machine_alerts_open ON machine_alerts (machine_id, figure) WHERE cleared_at = '';
	CREATE TABLE machine_suggestions (
		id          INTEGER PRIMARY KEY,
		machine_id  INTEGER NOT NULL REFERENCES machines(id),
		slots_from  INTEGER NOT NULL,
		slots_to    INTEGER NOT NULL,
		why         TEXT NOT NULL,
		raised_at   TEXT NOT NULL,
		answered_at TEXT NOT NULL DEFAULT '',
		answer      TEXT NOT NULL DEFAULT ''
	);
	CREATE UNIQUE INDEX machine_suggestions_open ON machine_suggestions (machine_id) WHERE answered_at = '';`,
	// 75: the time of each step of a ticket's build, on the machine that
	// built it, so a ticket built on a worker can be compared
	// with one built on the conductor. It stays last, after the 74 before it
	// (machine resources, alerts and suggestions), which this does not touch.
	`CREATE TABLE ticket_steps (
		id         INTEGER PRIMARY KEY,
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		ticket_key TEXT NOT NULL,
		repo       TEXT NOT NULL DEFAULT '',
		machine    TEXT NOT NULL,
		step       TEXT NOT NULL,
		started_at TEXT NOT NULL,
		ended_at   TEXT NOT NULL DEFAULT '',
		outcome    TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX ticket_steps_by_ticket ON ticket_steps (run_id, ticket_key, id);
	CREATE INDEX ticket_steps_by_machine ON ticket_steps (machine, started_at);`,
	// 76: a person's waivers of review findings, kept per ticket across
	// runs. It merged before another migration claimed 76, so it keeps 76 and the
	// other was renumbered to 77.
	`CREATE TABLE review_waivers (
		id         INTEGER PRIMARY KEY,
		run_id     INTEGER NOT NULL DEFAULT 0,
		ticket_key TEXT NOT NULL,
		file       TEXT NOT NULL DEFAULT '',
		rule       TEXT NOT NULL DEFAULT '',
		summary    TEXT NOT NULL,
		note       TEXT NOT NULL DEFAULT '',
		waived_by  TEXT NOT NULL,
		via        TEXT NOT NULL,
		created_at TEXT NOT NULL
	);
	CREATE UNIQUE INDEX review_waivers_once ON review_waivers (ticket_key, file, rule, summary);`,
	// 77: the run whose approved plan a run builds again, as a person's
	// resume does, 0 for its own plan: a ticket is retried once a
	// plan, so a new plan gives it its retry again and a resume does not.
	`ALTER TABLE runs ADD COLUMN plan_run INTEGER NOT NULL DEFAULT 0;`,
	// Given id 79 by the DB agent, as another ticket of the same run holds
	// 78: until that one merges this takes the next place after
	// 77, and whichever merges later moves behind the other. How many
	// hours a worker's figures are kept at full detail before they are
	// thinned to one an hour.
	`ALTER TABLE worker_settings ADD COLUMN figures_hours INTEGER NOT NULL DEFAULT 24;`,
	// 79: each in-stack check's measured CPU, in cores on average and at
	// its peak, and memory peak, by GitHub repo and check name, beside the
	// stack peaks: the check queue admits a check by them.
	`CREATE TABLE check_usage (
		repo        TEXT NOT NULL,
		check_name  TEXT NOT NULL,
		cores_avg   REAL NOT NULL,
		cores_peak  REAL NOT NULL,
		memory_peak INTEGER NOT NULL,
		measured_at TEXT NOT NULL,
		PRIMARY KEY (repo, check_name)
	);`,
	// 80: the server's own settings, one row: the plan usage limit
	// placement and every run hold machines to.
	`CREATE TABLE server_settings (
		id          INTEGER PRIMARY KEY CHECK (id = 1),
		usage_limit REAL NOT NULL
	);`,
	// 81: the machine a person pinned each ticket to, which builds every
	// turn of it while the pin lasts.
	`CREATE TABLE ticket_pins (
		ticket_key TEXT PRIMARY KEY,
		machine    TEXT NOT NULL,
		pinned_by  TEXT NOT NULL,
		created_at TEXT NOT NULL
	);`,
	// 82: changes to a ticket's acceptance criteria that afm could not
	// write, pending until a person closes each. One change is pending once.
	`CREATE TABLE criteria_edits (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		run_id     INTEGER NOT NULL,
		ticket     TEXT NOT NULL,
		change     TEXT NOT NULL,
		adds       TEXT NOT NULL,
		removes    TEXT NOT NULL,
		why        TEXT NOT NULL,
		created_at TEXT NOT NULL,
		closed_at  TEXT NOT NULL DEFAULT '',
		closed_by  TEXT NOT NULL DEFAULT ''
	);
	CREATE UNIQUE INDEX criteria_edits_pending ON criteria_edits(ticket, change) WHERE closed_at = '';`,
	// 83: what a ticket's comments were when afm recorded its merge, so a
	// tester's later ones are told from them whatever the tracker dates. The
	// run is the one that recorded the merge.
	`CREATE TABLE merge_comments (
		run_id     INTEGER NOT NULL REFERENCES runs(id),
		ticket_key TEXT NOT NULL,
		pr         INTEGER NOT NULL,
		comments   TEXT NOT NULL,
		created_at TEXT NOT NULL,
		PRIMARY KEY (ticket_key, pr)
	);`,
	// 84: a stack peak for each ticket stack measured, not one a repo, so an
	// unusual one is forgotten once newer stacks are measured. The peaks kept
	// so far are dropped: each was the largest ever seen, which says nothing
	// of a usual stack, and the stacks running are measured at the next sample.
	`DROP TABLE stack_peaks;
	CREATE TABLE stack_peaks (
		repo        TEXT NOT NULL,
		stack       TEXT NOT NULL,
		peak_bytes  INTEGER NOT NULL,
		measured_at TEXT NOT NULL,
		PRIMARY KEY (repo, stack)
	);`,
}

// migrate brings the schema up to date. Several afm processes may open one
// store at once (afm status beside a newly upgraded afm run), so each step
// takes SQLite's write lock first (BEGIN IMMEDIATE, which waits out a busy
// store) and reads the version inside it: a process that waited sees the
// other's work instead of applying the same migration twice. A current store
// is only read: hooks open it on every agent tool call, and taking the write
// lock there would make each call wait on afm run's writes.
func migrate(ctx context.Context, db *sql.DB) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	defer func() { _ = conn.Close() }()
	var version int
	if err := conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if version >= len(migrations) {
		return nil
	}
	for {
		done, err := step(ctx, conn)
		if err != nil || done {
			return err
		}
	}
}

// step applies the next pending migration under the write lock, or reports
// done when there is none.
func step(ctx context.Context, conn *sql.Conn) (done bool, err error) {
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return false, fmt.Errorf("migrate: lock: %w", err)
	}
	defer func() {
		if err != nil {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	var version int
	if err := conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return false, fmt.Errorf("read schema version: %w", err)
	}
	if version >= len(migrations) {
		if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
			return false, fmt.Errorf("migrate: commit: %w", err)
		}
		return true, nil
	}
	if _, err := conn.ExecContext(ctx, migrations[version]); err != nil {
		return false, fmt.Errorf("migration %d: %w", version+1, err)
	}
	// PRAGMA takes no bound parameters; version is an int we control.
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", version+1)); err != nil {
		return false, fmt.Errorf("migration %d: record version: %w", version+1, err)
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return false, fmt.Errorf("migration %d: commit: %w", version+1, err)
	}
	return false, nil
}
