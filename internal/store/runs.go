package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Run is one `afm run` for an epic, recording who started it.
type Run struct {
	ID        int64
	Epic      string
	StartedBy string
	State     string
	StartedAt time.Time
	Version   string // the afm build that ran it
	Repo      string // the GitHub repository, owner/name
	// BuilderAllow are the tool patterns added to the builder's allowed
	// tools, one per line, kept with the plan a person approves. A string
	// keeps Run comparable.
	BuilderAllow string
	Base         string // the branch it builds on; empty until it starts
	// UsageMax is the plan usage (0 to 1) at which no new ticket starts and
	// WeeklyCap the weekly usage that stops the run; both zero until it
	// starts.
	UsageMax  float64
	WeeklyCap float64
}

// CreateRun stores a new run, stamping its start time, and returns it with
// its ID filled in.
func (s *Store) CreateRun(ctx context.Context, r Run) (Run, error) {
	now := s.stamp()
	repo, err := canonRepo(ctx, s.db, r.Repo)
	if err != nil {
		return Run{}, fmt.Errorf("create run for %s: %w", r.Epic, err)
	}
	r.Repo = repo
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO runs (epic, started_by, state, started_at, version, repo, builder_allow) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		r.Epic, r.StartedBy, r.State, now, r.Version, r.Repo, r.BuilderAllow)
	if err != nil {
		return Run{}, fmt.Errorf("create run for %s: %w", r.Epic, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Run{}, fmt.Errorf("create run for %s: read id: %w", r.Epic, err)
	}
	return s.GetRun(ctx, id)
}

// GetRun returns the run with the given ID, or an error wrapping ErrNotFound.
func (s *Store) GetRun(ctx context.Context, id int64) (Run, error) {
	var r Run
	var started string
	err := s.db.QueryRowContext(ctx,
		`SELECT id, epic, started_by, state, started_at, version, repo, builder_allow, base, usage_max, weekly_cap FROM runs WHERE id = ?`, id).
		Scan(&r.ID, &r.Epic, &r.StartedBy, &r.State, &started, &r.Version, &r.Repo, &r.BuilderAllow, &r.Base, &r.UsageMax, &r.WeeklyCap)
	if err != nil {
		return Run{}, notFound(err, fmt.Sprintf("get run %d", id))
	}
	if r.StartedAt, err = parseTime(started); err != nil {
		return Run{}, fmt.Errorf("get run %d: %w", id, err)
	}
	return r, nil
}

// SetRunState changes a run's state, or returns an error wrapping ErrNotFound.
func (s *Store) SetRunState(ctx context.Context, id int64, state string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE runs SET state = ? WHERE id = ?`, state, id)
	if err != nil {
		return fmt.Errorf("set state of run %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("set state of run %d: %w", id, err)
	}
	if n == 0 {
		return fmt.Errorf("set state of run %d: %w", id, ErrNotFound)
	}
	return nil
}

// SetRunBase records the branch a run builds on, or returns an error
// wrapping ErrNotFound.
func (s *Store) SetRunBase(ctx context.Context, id int64, base string) error {
	return execOne(ctx, s.db, fmt.Sprintf("set base of run %d", id), `UPDATE runs SET base = ? WHERE id = ?`, base, id)
}

// SetRunLimits records the plan usage limits a run enforces, or returns an
// error wrapping ErrNotFound.
func (s *Store) SetRunLimits(ctx context.Context, id int64, usageMax, weeklyCap float64) error {
	return execOne(ctx, s.db, fmt.Sprintf("set limits of run %d", id),
		`UPDATE runs SET usage_max = ?, weekly_cap = ? WHERE id = ?`, usageMax, weeklyCap, id)
}

// RunRepo is one repo a run builds in: the GitHub repository (owner/name),
// its local clone, git remote, base branch and the root its worktrees go
// under.
type RunRepo struct {
	Repo      string
	Dir       string
	Remote    string
	Base      string
	Worktrees string
}

// SetRunRepos replaces a run's repos with list, in order. An empty list, a
// repo with no name or one named twice is refused and nothing is written.
func (s *Store) SetRunRepos(ctx context.Context, runID int64, list []RunRepo) error {
	what := fmt.Sprintf("set repos of run %d", runID)
	if err := checkRunRepos(list); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM runs WHERE id = ?`, runID).Scan(&id); err != nil {
		return notFound(err, what)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM run_repos WHERE run_id = ?`, runID); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	for i, r := range list {
		if r.Repo, err = canonRepo(ctx, tx, r.Repo); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO run_repos (run_id, seq, repo, dir, remote, base, worktrees) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			runID, i, r.Repo, r.Dir, r.Remote, r.Base, r.Worktrees); err != nil {
			return fmt.Errorf("%s: %s: %w", what, r.Repo, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

func checkRunRepos(list []RunRepo) error {
	if len(list) == 0 {
		return errors.New("a run needs at least one repo")
	}
	seen := map[string]bool{}
	for i, r := range list {
		name := strings.ToLower(strings.TrimSpace(r.Repo))
		switch {
		case name == "":
			return fmt.Errorf("repo %d has no name", i+1)
		case seen[name]:
			return fmt.Errorf("repo %s is named twice", r.Repo)
		}
		seen[name] = true
	}
	return nil
}

// RunRepos returns a run's repos in the order set. A run whose repos were
// never set, as every run stored before runs held several, is its one
// repo, or none when it names none.
func (s *Store) RunRepos(ctx context.Context, runID int64) ([]RunRepo, error) {
	run, err := s.GetRun(ctx, runID)
	if err != nil {
		return nil, fmt.Errorf("repos of run %d: %w", runID, err)
	}
	list, err := queryAll(ctx, s.db, fmt.Sprintf("repos of run %d", runID), scanRunRepo,
		`SELECT repo, dir, remote, base, worktrees FROM run_repos WHERE run_id = ? ORDER BY seq`, runID)
	if err != nil {
		return nil, err
	}
	switch {
	case len(list) > 0:
		return list, nil
	case run.Repo == "":
		return []RunRepo{}, nil
	}
	return []RunRepo{{Repo: run.Repo, Base: run.Base}}, nil
}

func scanRunRepo(sc scanner) (RunRepo, error) {
	var r RunRepo
	err := sc.Scan(&r.Repo, &r.Dir, &r.Remote, &r.Base, &r.Worktrees)
	return r, err //nolint:wrapcheck // queryAll wraps
}

// canonRepo is the spelling of repo afm stores: GitHub's, once SetRepoName
// recorded it; before that one afm already holds with capitals, or else
// repo as given. GitHub names are not case-sensitive, so a name typed in
// lowercase must not split a repo in two.
func canonRepo(ctx context.Context, q querier, repo string) (string, error) {
	if repo == "" {
		return "", nil
	}
	var got string
	err := q.QueryRowContext(ctx, `SELECT COALESCE(
		(SELECT name FROM repo_names WHERE key = lower(?1)),
		(SELECT repo FROM (SELECT repo FROM runs UNION SELECT repo FROM run_repos UNION SELECT repo FROM tickets)
		 WHERE repo = ?1 COLLATE NOCASE AND repo <> lower(repo) ORDER BY repo LIMIT 1), '')`, repo).Scan(&got)
	if err == nil && got == "" {
		err = sql.ErrNoRows
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return repo, nil
	case err != nil:
		return "", fmt.Errorf("spell repo %s: %w", repo, err)
	}
	return got, nil
}

// heldReposSQL lists the repos a run holds, its set ones and its Run.Repo;
// it takes the run id twice. Repo names are compared whatever their case,
// as GitHub compares them: COLLATE NOCASE on the left of IN.
const heldReposSQL = `SELECT repo FROM run_repos WHERE run_id = ? UNION SELECT repo FROM runs WHERE id = ?`

// holdsRepoSQL is true for a run, whose id is the column col, holding the
// repo bound to its two placeholders, whatever its case.
func holdsRepoSQL(col string) string {
	return "(" + col + " IN (SELECT id FROM runs WHERE repo = ? COLLATE NOCASE) OR " +
		col + " IN (SELECT run_id FROM run_repos WHERE repo = ? COLLATE NOCASE))"
}

// ticketRepo is key's repo in a run: its saved row's, or the run's Run.Repo
// when the run has no row for it. A run that does not exist wraps
// ErrNotFound.
func ticketRepo(ctx context.Context, q querier, runID int64, key string) (string, error) {
	var repo string
	err := q.QueryRowContext(ctx,
		`SELECT COALESCE((SELECT t.repo FROM tickets t WHERE t.run_id = r.id AND t.key = ?), r.repo) FROM runs r WHERE r.id = ?`,
		key, runID).Scan(&repo)
	if err != nil {
		return "", notFound(err, fmt.Sprintf("repo of %s in run %d", key, runID))
	}
	return repo, nil
}

// querier is the part of *sql.DB and *sql.Tx a one-row read needs.
type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// ListRuns returns every run in state, oldest first.
func (s *Store) ListRuns(ctx context.Context, state string) ([]Run, error) {
	ids, err := queryAll(ctx, s.db, "list "+state+" runs", scanID,
		`SELECT id FROM runs WHERE state = ? ORDER BY id`, state)
	if err != nil {
		return nil, err
	}
	return s.getRuns(ctx, ids)
}

// AllRuns returns every run, newest first. IDs grow with each run, so id
// order is start order with no ties.
func (s *Store) AllRuns(ctx context.Context) ([]Run, error) {
	ids, err := queryAll(ctx, s.db, "list runs", scanID, `SELECT id FROM runs ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	return s.getRuns(ctx, ids)
}

func (s *Store) getRuns(ctx context.Context, ids []int64) ([]Run, error) {
	out := make([]Run, 0, len(ids))
	for _, id := range ids {
		r, err := s.GetRun(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

func scanID(sc scanner) (int64, error) {
	var id int64
	err := sc.Scan(&id)
	return id, err //nolint:wrapcheck // queryAll wraps
}

// LatestRun returns the most recent run, or an error wrapping ErrNotFound.
func (s *Store) LatestRun(ctx context.Context) (Run, error) {
	var id int64
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM runs ORDER BY id DESC LIMIT 1`).Scan(&id); err != nil {
		return Run{}, notFound(err, "latest run")
	}
	return s.GetRun(ctx, id)
}

// InterruptRun ends a run that afm left running without saying how it ended,
// as when afm crashed: its building tickets would keep their leases forever,
// as building leases never expire. In one transaction it saves those tickets
// as interrupted, releases every granted lease of the run with reason (those
// of building tickets as released by a stop, LeaseStoppedReason), and
// stops the run. It returns the interrupted tickets' keys, sorted, or an error
// wrapping ErrNotFound when the run is missing or no longer running.
func (s *Store) InterruptRun(ctx context.Context, id int64, reason string) ([]string, error) {
	what := fmt.Sprintf("interrupt run %d", id)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	defer func() { _ = tx.Rollback() }()
	// The run is stopped only if it is still running, so one that ended
	// meanwhile is left as it is.
	res, err := tx.ExecContext(ctx, `UPDATE runs SET state = ? WHERE id = ? AND state = ?`, RunStopped, id, RunRunning)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	if n == 0 {
		return nil, fmt.Errorf("%s: no such running run: %w", what, ErrNotFound)
	}
	keys, err := buildingKeys(ctx, tx, id)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	now := s.stamp()
	// A building ticket's leases are marked released by a stop, so the run,
	// when continued, gives them back (KeepStoppedLeases).
	if _, err := tx.ExecContext(ctx,
		`UPDATE leases SET state = ?, reason = ?, updated_at = ? WHERE run_id = ? AND state = ?
		   AND ticket_key IN (SELECT key FROM tickets WHERE run_id = ? AND state = ?)`,
		LeaseReleased, LeaseStoppedReason+": "+reason, now, id, LeaseGranted, id, TicketBuilding); err != nil {
		return nil, fmt.Errorf("%s: building leases: %w", what, err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE tickets SET state = ?, updated_at = ? WHERE run_id = ? AND state = ?`,
		TicketInterrupted, now, id, TicketBuilding); err != nil {
		return nil, fmt.Errorf("%s: tickets: %w", what, err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE leases SET state = ?, reason = ?, updated_at = ? WHERE run_id = ? AND state = ?`,
		LeaseReleased, reason, now, id, LeaseGranted); err != nil {
		return nil, fmt.Errorf("%s: leases: %w", what, err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("%s: commit: %w", what, err)
	}
	return keys, nil
}

func buildingKeys(ctx context.Context, tx *sql.Tx, runID int64) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT key FROM tickets WHERE run_id = ? AND state = ? ORDER BY key`, runID, TicketBuilding)
	if err != nil {
		return nil, fmt.Errorf("list building tickets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, fmt.Errorf("list building tickets: %w", err)
		}
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list building tickets: %w", err)
	}
	return keys, nil
}

// Tokens is what one or more agent turns used and cost, as the runtime
// reported it.
type Tokens struct {
	Input      int64
	CacheWrite int64
	CacheRead  int64
	Output     int64
	CostUSD    float64
}

// Add returns the sum of t and o, field by field.
func (t Tokens) Add(o Tokens) Tokens {
	return Tokens{
		Input: t.Input + o.Input, CacheWrite: t.CacheWrite + o.CacheWrite, CacheRead: t.CacheRead + o.CacheRead,
		Output: t.Output + o.Output, CostUSD: t.CostUSD + o.CostUSD,
	}
}

// IsZero reports whether nothing was used or spent.
func (t Tokens) IsZero() bool { return t == Tokens{} }

// TurnUsage is one agent turn's use. Ticket is empty for a turn not on one
// ticket, such as the architect's.
type TurnUsage struct {
	ID        int64
	RunID     int64
	Role      string
	Agent     string
	Ticket    string
	Session   string // the runtime's session, when it named one
	Tokens    Tokens
	CreatedAt time.Time
}

// UsageTotal is a run's turns of one role on one ticket, summed.
type UsageTotal struct {
	Ticket string
	Role   string
	Turns  int
	Tokens Tokens
}

// RecordTurnUsage stores one turn's use, stamping its time, and returns it
// with its ID filled in. The run must exist.
func (s *Store) RecordTurnUsage(ctx context.Context, u TurnUsage) (TurnUsage, error) {
	now := s.now().UTC()
	t := u.Tokens
	id, err := insertID(ctx, s.db, fmt.Sprintf("record %s turn usage in run %d", u.Role, u.RunID),
		`INSERT INTO turn_usage (run_id, role, agent, ticket_key, input_tokens, cache_write_tokens, cache_read_tokens,
		output_tokens, cost_usd, session_id, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.RunID, u.Role, u.Agent, u.Ticket, t.Input, t.CacheWrite, t.CacheRead, t.Output, t.CostUSD, u.Session, now.Format(timeLayout))
	if err != nil {
		return TurnUsage{}, err
	}
	u.ID, u.CreatedAt = id, now
	return u, nil
}

// UsageTotals returns a run's turns summed by ticket and role, sorted by
// ticket then role.
func (s *Store) UsageTotals(ctx context.Context, runID int64) ([]UsageTotal, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("usage totals of run %d", runID), scanUsageTotal,
		`SELECT ticket_key, role, count(*), sum(input_tokens), sum(cache_write_tokens), sum(cache_read_tokens),
		sum(output_tokens), sum(cost_usd)
		FROM turn_usage WHERE run_id = ? GROUP BY ticket_key, role ORDER BY ticket_key, role`, runID)
}

func scanUsageTotal(sc scanner) (UsageTotal, error) {
	var u UsageTotal
	t := &u.Tokens
	err := sc.Scan(&u.Ticket, &u.Role, &u.Turns, &t.Input, &t.CacheWrite, &t.CacheRead, &t.Output, &t.CostUSD)
	return u, err //nolint:wrapcheck // queryAll wraps
}
