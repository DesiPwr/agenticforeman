package plan

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// RulingApproved is the DB agent's ruling on a schema change it lets the
// builder push.
const RulingApproved = "approved"

// Events the DB agent writes to the run's stream, each about one ticket.
// The body is a dbBody.
const (
	EventDBClaimAsked     = "db_claim_asked"     // a claim on a DB-owned surface went to the DB agent
	EventDBClaimGranted   = "db_claim_granted"   // granted, with the ticket's migration id
	EventDBClaimRefused   = "db_claim_refused"   // refused, with why
	EventDBReviewAsked    = "db_review_asked"    // a schema change went to the DB agent before the push
	EventDBReviewApproved = "db_review_approved" // the change may be pushed
	EventDBReviewRefused  = "db_review_refused"  // the change goes back to the builder, with why
)

// DBEventKinds are the events DBState reads.
var DBEventKinds = []string{EventDBClaimAsked, EventDBClaimGranted, EventDBClaimRefused,
	EventDBReviewAsked, EventDBReviewApproved, EventDBReviewRefused}

// Where a ticket stands with the DB agent, as DBState reports it.
const (
	DBDeciding      = "deciding"
	DBGranted       = "granted"
	DBRefused       = "refused"
	DBReviewing     = "reviewing"
	DBApproved      = "approved"
	DBChangeRefused = "change_refused"
)

var dbStates = map[string]string{
	EventDBClaimAsked: DBDeciding, EventDBClaimGranted: DBGranted, EventDBClaimRefused: DBRefused,
	EventDBReviewAsked: DBReviewing, EventDBReviewApproved: DBApproved, EventDBReviewRefused: DBChangeRefused,
}

// dbBody is a DB event's body.
type dbBody struct {
	Surface     string   `json:"surface,omitempty"`
	Request     int64    `json:"request,omitempty"`
	Migration   string   `json:"migration,omitempty"`
	Files       []string `json:"files,omitempty"`
	Reason      string   `json:"reason,omitempty"`
	ByConductor bool     `json:"by_conductor,omitempty"`
}

// DBState reads a ticket's DB events, oldest first, and returns where it
// stands with the DB agent, the last decision's reason, and the migration
// id it was last given.
func DBState(evs []store.Event) (state, reason, migration string) {
	for _, e := range evs {
		st, ok := dbStates[e.Kind]
		if !ok {
			continue
		}
		state, reason = st, ""
		var b dbBody
		if json.Unmarshal([]byte(e.Body), &b) == nil {
			reason = b.Reason
			migration = cmp.Or(b.Migration, migration)
		}
	}
	return state, reason, migration
}

// DBRecords are the hub's records the DB agent reads and writes.
// *store.Store is one.
type DBRecords interface {
	ListSurfaces(ctx context.Context, runID int64) ([]store.Surface, error)
	ListLeases(ctx context.Context, runID int64) ([]store.Lease, error)
	ListMigrations(ctx context.Context, runID int64) ([]store.Migration, error)
	SetLeaseState(ctx context.Context, runID, id int64, state, reason string) error
	SendMessage(ctx context.Context, m store.Message) (store.Message, error)
	AppendEvent(ctx context.Context, e store.Event) (store.Event, error)
	RecordDecision(ctx context.Context, d store.Decision) (store.Decision, error)
	// For telling a turn why its grant call failed.
	LastEventID(ctx context.Context, runID int64) (int64, error)
	ListSubjectEvents(ctx context.Context, runID int64, subject string, kinds ...string) ([]store.Event, error)
	// For naming a surface in events as the run shows it.
	ShowSurface(ctx context.Context, runID int64, repo, name string) (string, error)
}

// DBConfig sets up the DB agent for one run: the repo it reads and the
// runtime flags for its turns. RepoDirs are the clones of the run's repos
// by owner/name, so a turn about one repo's migrations runs in that repo;
// a repo it does not name is read in Dir.
type DBConfig struct {
	RunID    int64
	Dir      string
	RepoDirs map[string]string
	Args     []string
}

// DB is the DB agent: it owns the migrations surface, grants its leases
// with a migration id each, and reviews schema changes before a push. Each
// decision is a fresh turn, as the architect's are; turns run one at a
// time, as one DB agent serves the database.
type DB struct {
	rt  Runner
	rec DBRecords
	cfg DBConfig
	mu  sync.Mutex
}

// NewDB returns the DB agent for one run.
func NewDB(rt Runner, rec DBRecords, cfg DBConfig) (*DB, error) {
	if cfg.RunID <= 0 {
		return nil, errors.New("db agent: a run is required")
	}
	return &DB{rt: rt, rec: rec, cfg: cfg}, nil
}

// SchemaChange is what a ticket's branch changes inside DB-owned surfaces,
// put to the DB agent before the push.
type SchemaChange struct {
	Ticket Ticket
	Files  []string
	Diff   string
}

// dbBrief is the DB agent's role. The rules that must hold (one id per
// ticket, only the owner grants) are enforced by the hub, not this text.
const dbBrief = `You are the DB agent for this repo's afm run. afm builds tickets in parallel with builder agents, each on its own branch.
You own the migrations surface: you grant or refuse builders' claims on it, and review every change to an existing table before it is pushed. You do not edit files.

Rules (docs/design.md, Sandboxes and databases):
- Every granted claim gets the next migration id or timestamp, in the format the repo's migrations already use. Read the repo to find the highest one, and skip every id this run already gave out: two branches must never claim one version.
- Refuse a claim when another ticket's change to the same table would conflict with it, saying whether to wait or split the work.
- A change that only adds new tables, or new columns that existing rows and code can live without, is safe. A change that drops, renames or retypes what existing data or other tickets use is not, unless the ticket says why and the data survives it.
- When you refuse, give the builder a reason it can act on.
- When only a person can decide, such as a change that loses data the ticket says must survive, put it to them with the hub's ask_person tool: the question, the tickets it affects, 2 to 4 options, the one you recommend and why, and in hold the tickets that must wait for the answer, and its kind: product for requirements or behaviour (and whenever you are unsure), operator for the build host, tooling or afm itself.`

const dbUndecided = "the DB agent did not decide in two turns; ask a person, or try again later"

var dbAgent = runtime.Agent{Role: hub.RoleDB, Name: hub.RoleDB}

// DecideClaim has the DB agent grant a claim on a surface it owns, with a
// migration id, or refuse it with a reason, in fresh turns through the hub's
// grant tool, and tells the builder. A turn that decides nothing is tried
// once more; then the conductor refuses the claim.
func (d *DB) DecideClaim(ctx context.Context, c Claim) (Ruling, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	l := c.Lease
	shown, err := d.rec.ShowSurface(ctx, d.cfg.RunID, l.Repo, l.Surface)
	if err != nil {
		return Ruling{}, fmt.Errorf("name the surface: %w", err)
	}
	if err := d.event(ctx, EventDBClaimAsked, l.TicketKey, dbBody{Surface: shown, Request: l.ID}); err != nil {
		return Ruling{}, err
	}
	ru, err := d.turns(ctx, d.dir(l.Repo), func(problem error) (string, error) { return d.claimPrompt(ctx, c, problem) },
		func(context.Context, string) (Ruling, bool, error) { return d.claimRuling(ctx, l) })
	if err != nil {
		return Ruling{}, err
	}
	if ru.ByConductor {
		if err := d.rec.SetLeaseState(ctx, d.cfg.RunID, l.ID, store.LeaseRefused, ru.Reason); err != nil {
			return Ruling{}, fmt.Errorf("refuse lease request %d: %w", l.ID, err)
		}
	}
	kind := EventDBClaimRefused
	msg := fmt.Sprintf("Your claim on %s (request %d) was refused by the DB agent: %s", l.Surface, l.ID, ru.Reason)
	if ru.Decision == RulingGranted {
		kind = EventDBClaimGranted
		msg = fmt.Sprintf("Your claim on %s (request %d) was granted by the DB agent: %s Your migration id is %s: use exactly it for your migration. You may now edit inside it.",
			l.Surface, l.ID, ru.Reason, ru.Migration)
	}
	if err := d.event(ctx, kind, l.TicketKey, dbBody{Surface: shown, Request: l.ID, Migration: ru.Migration, Reason: ru.Reason, ByConductor: ru.ByConductor}); err != nil {
		return Ruling{}, err
	}
	question := fmt.Sprintf("Grant or refuse %s's claim on %s (request %d)?", l.TicketKey, l.Surface, l.ID)
	if err := d.record(ctx, store.DecisionLease, question, strings.TrimSpace(ru.Decision+" "+ru.Migration), ru, l.TicketKey); err != nil {
		return Ruling{}, err
	}
	if _, err := d.rec.SendMessage(ctx, store.Message{RunID: d.cfg.RunID, From: hub.RoleDB, To: hub.BuilderName(l.TicketKey), Kind: store.KindInfo, Body: msg}); err != nil {
		return Ruling{}, fmt.Errorf("tell %s the ruling: %w", l.TicketKey, err)
	}
	return ru, nil
}

func (d *DB) claimPrompt(ctx context.Context, c Claim, problem error) (string, error) {
	l := c.Lease
	surfaces, err := d.rec.ListSurfaces(ctx, d.cfg.RunID)
	if err != nil {
		return "", fmt.Errorf("read surfaces: %w", err)
	}
	given, err := d.given(ctx, l.Repo)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Claim\nGrant or refuse %s's claim on %s (request %d)?\n", l.TicketKey, l.Surface, l.ID)
	if i := slices.IndexFunc(surfaces, func(s store.Surface) bool { return s.Repo == l.Repo && s.Name == l.Surface }); i >= 0 {
		fmt.Fprintf(&b, "Surface %s: paths %s\n", l.Surface, strings.Join(surfaces[i].Paths, ", "))
	}
	fmt.Fprintf(&b, "\nTicket %s: %s\n%s\nWhy it asks: %s\n", c.Ticket.Key, c.Ticket.Title, c.Ticket.Description, cmp.Or(l.Reason, "(no reason given)"))
	b.WriteString("\n# Migration ids this run already gave out\n" + given)
	fmt.Fprintf(&b, "\n# Decide\nCall grant(request %d, yes true, reason, migration) with the next free migration id, or grant(request %d, yes false, reason). "+
		"Then end your reply with one line: Reason: <one or two sentences>.\n", l.ID, l.ID)
	if problem != nil {
		fmt.Fprintf(&b, "\nYour last turn did not decide: %v. Decide now with the grant tool.\n", problem)
	}
	return b.String(), nil
}

// given lists the run's migration ids, the tickets they went to and the
// requests they were granted under in this run, with where a carried one
// came from. Only these requests are open here: naming the last run's
// grant sent a ticket to a lease the run did not have. Ids are kept per repo,
// so only repo's are listed: another repo's migrations are no bar to it.
func (d *DB) given(ctx context.Context, repo string) (string, error) {
	ms, err := d.rec.ListMigrations(ctx, d.cfg.RunID)
	if err != nil {
		return "", fmt.Errorf("read migration ids: %w", err)
	}
	if repo != "" {
		ms = slices.DeleteFunc(ms, func(m store.Migration) bool { return m.Repo != repo })
	}
	if len(ms) == 0 {
		return "(none yet)\n", nil
	}
	leases, err := d.rec.ListLeases(ctx, d.cfg.RunID)
	if err != nil {
		return "", fmt.Errorf("read leases: %w", err)
	}
	var b strings.Builder
	for _, m := range ms {
		fmt.Fprintf(&b, "- %s: %s, request %d", m.ID, m.TicketKey, m.LeaseID)
		if i := slices.IndexFunc(leases, func(l store.Lease) bool { return l.ID == m.LeaseID }); i >= 0 {
			if l := leases[i]; l.CarriedFrom != 0 {
				fmt.Fprintf(&b, ", carried from run %d's request %d", l.CarriedRun, l.CarriedFrom)
			}
			if l := leases[i]; l.State != store.LeaseGranted {
				fmt.Fprintf(&b, " (%s)", l.State)
			}
		}
		b.WriteString("\n")
	}
	b.WriteString("Name only these requests in a reason, and none marked released: a grant from an earlier run is not open in this one.\n")
	return b.String(), nil
}

// claimRuling reads what the turn's grant call did to the lease.
func (d *DB) claimRuling(ctx context.Context, l store.Lease) (Ruling, bool, error) {
	leases, err := d.rec.ListLeases(ctx, d.cfg.RunID)
	if err != nil {
		return Ruling{}, false, fmt.Errorf("read leases: %w", err)
	}
	i := slices.IndexFunc(leases, func(x store.Lease) bool { return x.ID == l.ID })
	if i < 0 {
		return Ruling{}, false, fmt.Errorf("lease request %d: %w", l.ID, store.ErrNotFound)
	}
	switch leases[i].State {
	case store.LeaseGranted, store.LeaseReleased:
		ms, err := d.rec.ListMigrations(ctx, d.cfg.RunID)
		if err != nil {
			return Ruling{}, false, fmt.Errorf("read migration ids: %w", err)
		}
		ru := Ruling{Decision: RulingGranted, Reason: leases[i].Reason}
		if j := slices.IndexFunc(ms, func(m store.Migration) bool { return m.LeaseID == l.ID }); j >= 0 {
			ru.Migration = ms[j].ID
		}
		return ru, true, nil
	case store.LeaseRefused:
		return Ruling{Decision: RulingRefused, Reason: leases[i].Reason}, true, nil
	}
	return Ruling{}, false, nil
}

// ReviewChange has the DB agent approve a schema change before the push, or
// refuse it with the reason the builder must act on. A reply that cannot be
// used is tried once more; then the conductor refuses the change, which
// ByConductor marks so the caller does not send it back to the builder.
func (d *DB) ReviewChange(ctx context.Context, ch SchemaChange) (Ruling, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	key := ch.Ticket.Key
	if err := d.event(ctx, EventDBReviewAsked, key, dbBody{Files: ch.Files}); err != nil {
		return Ruling{}, err
	}
	ru, err := d.turns(ctx, d.dir(ch.Ticket.Repo), func(problem error) (string, error) { return reviewPrompt(ch, problem), nil },
		func(_ context.Context, text string) (Ruling, bool, error) { return reviewRuling(text) })
	if err != nil {
		return Ruling{}, err
	}
	kind := EventDBReviewRefused
	if ru.Decision == RulingApproved {
		kind = EventDBReviewApproved
	}
	if err := d.event(ctx, kind, key, dbBody{Files: ch.Files, Reason: ru.Reason, ByConductor: ru.ByConductor}); err != nil {
		return Ruling{}, err
	}
	return ru, d.record(ctx, store.DecisionSchema, fmt.Sprintf("May %s push its change to %s?", key, strings.Join(ch.Files, ", ")), ru.Decision, ru, key)
}

func reviewPrompt(ch SchemaChange, problem error) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Review\nTicket %s (%s) changes the schema. May its builder push this change?\n", ch.Ticket.Key, ch.Ticket.Title)
	if ch.Ticket.Description != "" {
		b.WriteString(ch.Ticket.Description + "\n")
	}
	b.WriteString("\nFiles changed inside the migrations surface:\n")
	for _, f := range ch.Files {
		b.WriteString("- " + f + "\n")
	}
	b.WriteString("\nThe change:\n```diff\n" + ch.Diff + "\n```\n")
	b.WriteString("\n# Reply\nReply with exactly one JSON object and nothing else:\n" + `{"approve": true, "reason": "<one or two sentences>"}` + "\n")
	if problem != nil {
		fmt.Fprintf(&b, "\nYour previous reply could not be used: %v. Reply with only the JSON object.\n", problem)
	}
	return b.String()
}

func reviewRuling(text string) (Ruling, bool, error) {
	var r struct {
		Approve *bool  `json:"approve"`
		Reason  string `json:"reason"`
	}
	if err := decodeStrict(text, &r); err != nil {
		return Ruling{}, false, fmt.Errorf("%w: %w", errUnusable, err)
	}
	if r.Approve == nil || strings.TrimSpace(r.Reason) == "" {
		return Ruling{}, false, fmt.Errorf("%w: approve and reason are both required", errUnusable)
	}
	if *r.Approve {
		return Ruling{Decision: RulingApproved, Reason: r.Reason}, true, nil
	}
	return Ruling{Decision: RulingRefused, Reason: r.Reason}, true, nil
}

// dir is the clone of repo, owner/name, where its migrations are read: its
// own in RepoDirs, else Dir.
func (d *DB) dir(repo string) string {
	for r, dir := range d.cfg.RepoDirs {
		if strings.EqualFold(r, repo) {
			return dir
		}
	}
	return d.cfg.Dir
}

// turns runs fresh DB agent turns in dir until one decides, at most two,
// and returns the conductor's refusal when neither did. A failed turn
// counts as one that decided nothing, except an auth failure, the usage cap
// or a cancel, which are returned as they are.
func (d *DB) turns(ctx context.Context, dir string, prompt func(problem error) (string, error),
	ruled func(ctx context.Context, text string) (Ruling, bool, error),
) (Ruling, error) {
	var problem error
	for range 2 {
		p, err := prompt(problem)
		if err != nil {
			return Ruling{}, err
		}
		before, err := d.rec.LastEventID(ctx, d.cfg.RunID)
		if err != nil {
			return Ruling{}, fmt.Errorf("read the event log: %w", err)
		}
		res, err := d.rt.Start(ctx, runtime.Request{Dir: dir, Brief: dbBrief, Prompt: p, Args: d.cfg.Args, Agent: dbAgent})
		if stops(ctx, err) {
			return Ruling{}, fmt.Errorf("db agent turn: %w", err)
		}
		if err != nil {
			problem = fmt.Errorf("the turn failed: %w", err)
			continue
		}
		ru, ok, err := ruled(ctx, res.Text)
		if errors.Is(err, errUnusable) {
			problem = err
			continue
		}
		if err != nil {
			return Ruling{}, err
		}
		if ok {
			return ru, nil
		}
		problem = d.failedGrant(ctx, before)
	}
	return Ruling{Decision: RulingRefused, Reason: dbUndecided, ByConductor: true}, nil
}

// failedGrant is why a turn decided nothing: the last of its grant calls
// that failed, from the hub's record of it (a migration id another ticket
// has, say), so the next turn can pick another.
func (d *DB) failedGrant(ctx context.Context, after int64) error {
	evs, err := d.rec.ListSubjectEvents(ctx, d.cfg.RunID, "grant", hub.EventToolCall)
	if err != nil {
		return fmt.Errorf("no grant call decided the request (its calls could not be read: %w)", err)
	}
	problem := errors.New("no grant call decided the request")
	for _, e := range evs {
		var c hub.CallRecord
		if e.ID <= after || json.Unmarshal([]byte(e.Body), &c) != nil || c.Role != hub.RoleDB || c.Outcome == hub.OutcomeOK {
			continue
		}
		problem = fmt.Errorf("your grant call failed: %s", c.Detail)
	}
	return problem
}

// event writes a DB event about a ticket.
func (d *DB) event(ctx context.Context, kind, ticket string, b dbBody) error {
	body, err := json.Marshal(b)
	if err != nil {
		return fmt.Errorf("encode %s event: %w", kind, err)
	}
	if _, err := d.rec.AppendEvent(ctx, store.Event{RunID: d.cfg.RunID, Kind: kind, Subject: ticket, Body: string(body)}); err != nil {
		return fmt.Errorf("record %s for %s: %w", kind, ticket, err)
	}
	return nil
}

// record keeps the ruling as a decision, so later agents and people see it.
func (d *DB) record(ctx context.Context, kind, question, answer string, ru Ruling, ticket string) error {
	if ru.ByConductor {
		answer += " (by the conductor)"
	}
	_, err := d.rec.RecordDecision(ctx, store.Decision{RunID: d.cfg.RunID, Kind: kind, Question: question, Answer: answer, Reason: ru.Reason, Tickets: []string{ticket}})
	if err != nil {
		return fmt.Errorf("record the DB agent's decision: %w", err)
	}
	return nil
}
