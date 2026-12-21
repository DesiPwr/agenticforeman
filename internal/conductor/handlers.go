package conductor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/testcmd"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// EventCheckMessage is a worker's check runner handing a result nobody
// waited for to the asker's inbox, as the conductor's runner does.
const EventCheckMessage = "check_message"

// agentKinds are the agent events a worker's driver records, which the
// conductor keeps under the agent with their session, as its own driver
// does, so the ticket's logs open here.
var agentKinds = []string{"agent_session", "agent_text", "agent_tool_use", "agent_turn_end"}

// ticketKinds are the events a worker records about the ticket itself.
var ticketKinds = []string{
	checkrun.EventChecks, checkrun.EventRequested, checkrun.EventStarted, checkrun.EventOutput, checkrun.EventFinished,
	checkrun.EventDelivered, checkrun.EventReused, checkrun.EventQueued, review.EventQAFindings, review.EventReviewFindings, EventStarted, EventPushed,
	sandbox.EventStack, sandbox.EventStackCheck, // the ticket's stack, up on the worker, and what ran in it
}

// agentRoles are the roles an agent on a worker may have.
var agentRoles = []string{hub.RoleBuilder, hub.RoleQA, hub.RoleReviewer}

// Work answers a machine asking for work: the first grant waiting for it,
// nil when there is none or the machine may not have any now.
func (d *Desk) Work(ctx context.Context, name string, req *workerproto.WorkRequest) (*workerproto.WorkGrant, error) {
	if req.Machine != name {
		return nil, fmt.Errorf("%w: the request names machine %q, not %q", api.ErrInvalid, req.Machine, name)
	}
	m, err := d.st.MachineByName(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("work for %s: %w", name, notFound(err))
	}
	if g, repeat := d.repeat(name, req); repeat {
		return g, nil
	}
	d.mu.Lock()
	d.asked[name] = *req
	queued := slices.Clone(d.queue[name])
	d.mu.Unlock()
	if req.Slots <= 0 || m.State != store.MachineOnline {
		return nil, nil
	}
	for _, tk := range queued {
		// A lease taken back in the record while its grant waited, before
		// the build waiting on it looked, is never handed out.
		if l, err := d.st.GetMachineLease(ctx, tk.grant.Lease); err != nil || !l.RevokedAt.IsZero() {
			continue
		}
		if d.take(tk) {
			g := tk.grant
			d.answeredWith(name, req.Request, g.Lease)
			d.cfg.Log.Info("a worker takes its grant", "ticket", g.Ticket.Key, "machine", name, "lease", g.Lease, "task", g.Task)
			return &g, nil
		}
	}
	return nil, nil
}

// take takes tk off its machine's queue, noting when, false when another
// ask took it.
func (d *Desk) take(tk *task) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	q := d.queue[tk.machine]
	i := slices.Index(q, tk)
	if i < 0 {
		return false
	}
	d.queue[tk.machine] = slices.Delete(q, i, i+1)
	tk.takenAt = d.cfg.Now()
	return true
}

// held is the live lease id machine name holds for ticket, or an error
// wrapping ErrLeaseRevoked, recorded on the ticket when its run is known.
func (d *Desk) held(ctx context.Context, name, id, ticket, what string) (store.MachineLease, error) {
	m, err := d.st.MachineByName(ctx, name)
	if err != nil {
		return store.MachineLease{}, fmt.Errorf("%s from %s: %w", what, name, notFound(err))
	}
	l, err := d.st.GetMachineLease(ctx, id)
	if err != nil {
		if isNotFound(err) {
			return store.MachineLease{}, errNotHeld("%s holds no lease %s", name, id)
		}
		return store.MachineLease{}, fmt.Errorf("%s from %s: %w", what, name, err)
	}
	var why string
	switch {
	case l.MachineID != m.ID:
		why = fmt.Sprintf("lease %s is not %s's", id, name)
	case !l.RevokedAt.IsZero():
		why = fmt.Sprintf("lease %s was taken back: %s", id, l.RevokedWhy)
	case ticket != "" && ticket != l.Ticket:
		why = fmt.Sprintf("lease %s is for %s, not %s", id, l.Ticket, ticket)
	}
	if why != "" {
		d.record(ctx, l.RunID, l.Ticket, EventRefused, refusedBody{Machine: name, Lease: id, What: what, Why: why})
		return store.MachineLease{}, errNotHeld("%s refused: %s", what, why)
	}
	return l, nil
}

// Push answers whether machine name may push the leased ticket's branch:
// only to that branch, and only while it holds the lease.
func (d *Desk) Push(ctx context.Context, name string, p *workerproto.PushRequest) error {
	l, err := d.held(ctx, name, p.Lease, p.Ticket, "push request")
	if err != nil {
		return err
	}
	tk := d.task(l.ID)
	switch {
	case tk == nil:
		return errNotHeld("push refused: no build of %s waits on lease %s", l.Ticket, l.ID)
	case p.Branch != tk.grant.Plan.Branch:
		return fmt.Errorf("%w: push refused: %s builds on %s, not %s", api.ErrInvalid, l.Ticket, tk.grant.Plan.Branch, p.Branch)
	}
	return nil
}

// Result takes a machine's result for the build waiting on its lease.
func (d *Desk) Result(ctx context.Context, name string, r *workerproto.Result) error {
	l, err := d.held(ctx, name, r.Lease, r.Ticket, "result")
	if err != nil {
		return err
	}
	tk := d.task(l.ID)
	if tk == nil {
		return errNotHeld("result refused: no build of %s waits on lease %s", l.Ticket, l.ID)
	}
	d.record(ctx, l.RunID, l.Ticket, EventResult, resultBody{Machine: name, Outcome: r.Outcome, Head: r.Head, Why: r.Why})
	select {
	case tk.result <- *r:
	default:
		return fmt.Errorf("%w: a result for lease %s was taken already", api.ErrConflict, l.ID)
	}
	return nil
}

// Event keeps one of a leased ticket's events in the conductor's log, as
// the conductor records its own builds'. Anything else is refused.
func (d *Desk) Event(ctx context.Context, name string, e *workerproto.EventReport) error {
	l, err := d.held(ctx, name, e.Lease, e.Ticket, e.Event)
	if err != nil {
		return err
	}
	// A step reported is a build started, which is never put back.
	d.Acknowledge(l.ID)
	switch {
	case slices.Contains(agentKinds, e.Event):
		return d.agentEvent(ctx, l, e)
	case slices.Contains(ticketKinds, e.Event):
		body, err := d.ticketBody(name, e)
		if err != nil {
			return err
		}
		_, err = d.st.AppendEvent(ctx, store.Event{RunID: l.RunID, Kind: e.Event, Subject: l.Ticket, Body: body})
		return err //nolint:wrapcheck // the store says what failed
	case e.Event == EventCheckMessage:
		return d.checkMessage(ctx, l, e.Detail)
	}
	return fmt.Errorf("%w: a worker does not report %q events", api.ErrInvalid, e.Event)
}

// ticketBody is e's body as kept: valid JSON, a worker's push naming the
// machine that pushed.
func (d *Desk) ticketBody(name string, e *workerproto.EventReport) (string, error) {
	if !json.Valid([]byte(e.Detail)) {
		return "", fmt.Errorf("%w: the %s event's detail is not JSON", api.ErrInvalid, e.Event)
	}
	if e.Event != EventPushed {
		return e.Detail, nil
	}
	var b map[string]any
	if err := json.Unmarshal([]byte(e.Detail), &b); err != nil || b == nil {
		return "", fmt.Errorf("%w: a push's detail is not an object", api.ErrInvalid)
	}
	b["machine"] = name
	out, err := json.Marshal(b)
	if err != nil {
		return "", fmt.Errorf("record a push: %w", err)
	}
	return string(out), nil
}

// agentEvent keeps an agent's event under the agent, who must work on the
// leased ticket, and keeps its session when it names one.
func (d *Desk) agentEvent(ctx context.Context, l store.MachineLease, e *workerproto.EventReport) error {
	var b struct {
		Agent  string `json:"agent"`
		Ticket string `json:"ticket"`
	}
	if err := json.Unmarshal([]byte(e.Detail), &b); err != nil {
		return fmt.Errorf("%w: the agent event's detail is not JSON: %w", api.ErrInvalid, err)
	}
	role, ok := agentOf(b.Agent, l.Ticket)
	if !ok || b.Ticket != l.Ticket {
		return fmt.Errorf("%w: agent %q of %q is not one of %s's", api.ErrInvalid, b.Agent, b.Ticket, l.Ticket)
	}
	if e.Event == "agent_session" && e.Session != "" {
		err := d.st.SaveSession(ctx, store.Session{ID: e.Session, RunID: l.RunID, TicketKey: l.Ticket, Role: role, Runtime: "claude"})
		if err != nil {
			return err //nolint:wrapcheck // the store says what failed
		}
	}
	_, err := d.st.AppendEvent(ctx, store.Event{RunID: l.RunID, Kind: e.Event, Subject: b.Agent, Body: e.Detail, Session: e.Session})
	return err //nolint:wrapcheck // the store says what failed
}

// agentOf is the role of agent when it is one of ticket's agents.
func agentOf(agent, ticket string) (string, bool) {
	role, key, ok := strings.Cut(agent, "-")
	if !ok || key != ticket || !slices.Contains(agentRoles, role) {
		return "", false
	}
	return role, true
}

// checkMessage hands a check's result to the inbox of the leased ticket's
// agent who asked, as the conductor's check runner does.
func (d *Desk) checkMessage(ctx context.Context, l store.MachineLease, detail string) error {
	var m struct {
		To   string `json:"to"`
		Body string `json:"body"`
	}
	if err := json.Unmarshal([]byte(detail), &m); err != nil {
		return fmt.Errorf("%w: the check message is not JSON: %w", api.ErrInvalid, err)
	}
	if _, ok := agentOf(m.To, l.Ticket); !ok {
		return fmt.Errorf("%w: %q is not one of %s's agents", api.ErrInvalid, m.To, l.Ticket)
	}
	_, err := d.st.SendMessage(ctx, store.Message{RunID: l.RunID, From: checkrun.From, To: m.To, Kind: store.KindInfo, Body: m.Body})
	return err //nolint:wrapcheck // the store says what failed
}

// Hub answers one MCP request of an agent on machine name, as afm hub
// answers it over stdio, for the agent of the call's role on the leased
// ticket: nil for a notification.
func (d *Desk) Hub(ctx context.Context, name string, c *workerproto.HubCall) ([]byte, error) {
	l, err := d.held(ctx, name, c.Lease, "", "hub call")
	if err != nil {
		return nil, err
	}
	if !slices.Contains(agentRoles, c.Role) {
		return nil, fmt.Errorf("%w: an agent on a worker is a builder, qa or reviewer, not %q", api.ErrInvalid, c.Role)
	}
	agent := c.Role + "-" + l.Ticket
	srv, err := hub.New(d.st, hub.Identity{RunID: l.RunID, Role: c.Role, Agent: agent, Ticket: l.Ticket})
	if err != nil {
		return nil, fmt.Errorf("hub for %s: %w", agent, err)
	}
	out, ok, err := srv.HandleLine(ctx, []byte(c.Line))
	if !ok {
		return nil, err //nolint:wrapcheck // hub errors say what failed
	}
	return out, err //nolint:wrapcheck // as above
}

// hookEvents are the hook events a worker's agent may send.
var hookEvents = []string{hub.HookPreToolUse, hub.HookPostToolUse, hub.HookPostToolUseFailure, hub.HookStop}

// Hook decides one hook of an agent on machine name, as afm hook decides
// it for an agent of the conductor's own, for the agent of the call's role
// on the leased ticket, from what the worker found in the worktree. It
// returns the hook's output, nil when it lets the call go ahead.
func (d *Desk) Hook(ctx context.Context, name string, c *workerproto.HookCall) ([]byte, error) {
	l, err := d.held(ctx, name, c.Lease, "", "hook")
	if err != nil {
		return nil, err
	}
	switch {
	case !slices.Contains(agentRoles, c.Role):
		return nil, fmt.Errorf("%w: an agent on a worker is a builder, qa or reviewer, not %q", api.ErrInvalid, c.Role)
	case !slices.Contains(hookEvents, c.Event):
		return nil, fmt.Errorf("%w: unknown hook event %q", api.ErrInvalid, c.Event)
	}
	var facts hub.WorktreeFacts
	if len(c.Facts) > 0 {
		if err := json.Unmarshal(c.Facts, &facts); err != nil {
			return nil, fmt.Errorf("%w: the hook's worktree facts are not JSON: %w", api.ErrInvalid, err)
		}
	}
	agent := c.Role + "-" + l.Ticket
	srv, err := hub.New(d.st, hub.Identity{RunID: l.RunID, Role: c.Role, Agent: agent, Ticket: l.Ticket})
	if err != nil {
		return nil, fmt.Errorf("hook for %s: %w", agent, err)
	}
	srv = srv.WithFacts(facts).WithGateCommands(c.GateCommands).WithGranted(c.Granted)
	if c.TestCommand != "" {
		t, err := testcmd.Parse(c.TestCommand)
		if err != nil {
			return nil, fmt.Errorf("%w: the run's test command: %w", api.ErrInvalid, err)
		}
		srv = srv.WithTestCommand(t)
	}
	var out bytes.Buffer
	if err := srv.Hook(ctx, c.Event, c.Root, strings.NewReader(c.Input), &out); err != nil {
		return nil, err //nolint:wrapcheck // hook errors name the event
	}
	if out.Len() == 0 {
		return nil, nil
	}
	return bytes.TrimSpace(out.Bytes()), nil
}

// LeaseEvents are the leased ticket's events after id after, which the
// worker's check runner reads its requests from.
func (d *Desk) LeaseEvents(ctx context.Context, name, lease string, after int64) ([]store.Event, error) {
	l, err := d.held(ctx, name, lease, "", "read events")
	if err != nil {
		return nil, err
	}
	evs, err := d.st.ListEvents(ctx, l.RunID, after)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what failed
	}
	return slices.DeleteFunc(evs, func(e store.Event) bool { return e.Subject != l.Ticket }), nil
}

// notFound is err as the API's not found when the store missed.
func notFound(err error) error {
	if isNotFound(err) {
		return fmt.Errorf("%w: %w", api.ErrNotFound, err)
	}
	return err
}
