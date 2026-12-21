package plan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/claudecli"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// hubRunner is an architect that acts through the hub's tools, as the
// agent's MCP server would let it: each turn makes the calls act returns,
// as the agent the request names, and replies with text.
type hubRunner struct {
	st   *store.Store
	run  int64
	act  func(turn int) (calls [][2]string, text string)
	err  []error // per turn, nil for none
	reqs []runtime.Request
}

func (h *hubRunner) Start(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	h.reqs = append(h.reqs, req)
	turn := len(h.reqs)
	if turn <= len(h.err) && h.err[turn-1] != nil {
		return runtime.Result{}, h.err[turn-1]
	}
	srv, err := hub.New(h.st, hub.Identity{RunID: h.run, Role: req.Agent.Role, Agent: req.Agent.Name, Ticket: req.Agent.Ticket})
	if err != nil {
		return runtime.Result{}, err
	}
	var text string
	if h.act != nil {
		var calls [][2]string
		calls, text = h.act(turn)
		for _, c := range calls {
			if res := srv.Call(ctx, c[0], json.RawMessage(c[1])); res.IsError {
				text += "\n(tool failed: " + res.Text() + ")"
			}
		}
	}
	return runtime.Result{SessionID: fmt.Sprintf("s%d", turn), Text: text}, nil
}

func brokerStore(t *testing.T) (*store.Store, int64) {
	t.Helper()
	ctx := context.Background()
	st, r := openStore(t)
	for _, sf := range []store.Surface{
		{RunID: r.ID, Name: "store.api", Paths: []string{"internal/store/**"}, Contract: "docs/contracts/store-api.md"},
		{RunID: r.ID, Name: "migrations", Paths: []string{"db/**"}, Owner: hub.RoleDB},
	} {
		if err := st.SaveSurface(ctx, sf); err != nil {
			t.Fatal(err)
		}
	}
	for _, ts := range []store.TicketSurface{
		{RunID: r.ID, TicketKey: "DEV-48", Surface: "store.api", Relation: store.RelProduces},
		{RunID: r.ID, TicketKey: "DEV-50", Surface: "store.api", Relation: store.RelConsumes},
	} {
		if err := st.LinkTicketSurface(ctx, ts); err != nil {
			t.Fatal(err)
		}
	}
	return st, r.ID
}

func propose(t *testing.T, st *store.Store, runID int64) Proposal {
	t.Helper()
	cv, err := st.ProposeContract(context.Background(), runID, "store.api", hub.BuilderName("DEV-48"), "FreezeContract(run, surface, version) error")
	if err != nil {
		t.Fatal(err)
	}
	return Proposal{Contract: cv, Consumers: []Ticket{{Key: "DEV-50", Title: "Status shows frozen contracts", Description: "Needs the frozen version."}}}
}

func inboxOf(t *testing.T, st *store.Store, runID int64, agent string) string {
	t.Helper()
	ms, err := st.Inbox(context.Background(), runID, agent)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, m := range ms {
		b.WriteString(m.Body + "\n")
	}
	return b.String()
}

func TestProposedContractIsFrozenThroughTheHub(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID := brokerStore(t)
	p := propose(t, st, runID)
	rt := &hubRunner{st: st, run: runID, act: func(int) ([][2]string, string) {
		return [][2]string{{"contract_freeze", `{"surface":"store.api","version":1}`}}, "Checked it.\nReason: it gives DEV-50 the frozen version it needs."
	}}
	ru, err := newArchitect(t, st, runID, rt).DecideContract(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if ru.Decision != RulingFrozen || ru.ByConductor || ru.Reason != "it gives DEV-50 the frozen version it needs." {
		t.Errorf("ruling = %+v, want frozen with the architect's reason", ru)
	}
	if len(rt.reqs) != 1 {
		t.Fatalf("%d turns, want one fresh turn", len(rt.reqs))
	}
	req := rt.reqs[0]
	if req.Agent.Role != hub.RoleArchitect || req.SessionID != "" || !strings.Contains(req.Brief, "contract_freeze") {
		t.Errorf("request = %+v, want a fresh architect turn briefed on the hub's tools", req)
	}
	for _, want := range []string{"# Your decision records so far", "# The hub's state now", "FreezeContract(run, surface, version) error",
		"DEV-50: Status shows frozen contracts", "Needs the frozen version.", "docs/contracts/store-api.md", "contract_refuse"} {
		if !strings.Contains(req.Prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, req.Prompt)
		}
	}
	if cv, err := st.FrozenContract(ctx, runID, "store.api"); err != nil || cv.Version != 1 {
		t.Errorf("frozen = %+v, %v; want v1", cv, err)
	}
	ds, _ := st.ListDecisions(ctx, runID)
	if len(ds) != 1 || ds[0].Kind != store.DecisionContract || ds[0].Answer != "frozen v1" || !strings.Contains(strings.Join(ds[0].Tickets, ","), "DEV-50") {
		t.Errorf("decisions = %+v, want the freeze recorded with the tickets it affects", ds)
	}
	if got := inboxOf(t, st, runID, hub.BuilderName("DEV-48")); !strings.Contains(got, "frozen") {
		t.Errorf("producer's inbox = %q, want word of the freeze", got)
	}
}

func TestProposedContractIsRefusedWithAReason(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID := brokerStore(t)
	p := propose(t, st, runID)
	rt := &hubRunner{st: st, run: runID, act: func(int) ([][2]string, string) {
		return [][2]string{{"contract_refuse", `{"surface":"store.api","version":1,"reason":"name the error cases"}`}}, "Reason: no error cases."
	}}
	ru, err := newArchitect(t, st, runID, rt).DecideContract(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if ru.Decision != RulingRefused || ru.Reason != "name the error cases" {
		t.Errorf("ruling = %+v, want refused with the tool's reason", ru)
	}
	if got := inboxOf(t, st, runID, hub.BuilderName("DEV-48")); !strings.Contains(got, "name the error cases") || !strings.Contains(got, "contract_propose") {
		t.Errorf("producer's inbox = %q, want the reason and how to propose again", got)
	}
}

func TestUndecidedProposalIsRefusedByTheConductor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID := brokerStore(t)
	p := propose(t, st, runID)
	rt := &hubRunner{st: st, run: runID, err: []error{errors.New("crashed")}}
	ru, err := newArchitect(t, st, runID, rt).DecideContract(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(rt.reqs) != 2 || !strings.Contains(rt.reqs[1].Prompt, "did not decide") {
		t.Fatalf("turns = %d, want a second turn told the first did not decide", len(rt.reqs))
	}
	if ru.Decision != RulingRefused || !ru.ByConductor {
		t.Errorf("ruling = %+v, want refused by the conductor", ru)
	}
	vs, _ := st.ListContractVersions(ctx, runID, "store.api")
	if vs[0].RefusedAt.IsZero() || !strings.Contains(vs[0].RefusedReason, "did not decide") {
		t.Errorf("v1 = %+v, want refused with why", vs[0])
	}
}

func TestBrokeringStopsOnAuthAndUsageFailures(t *testing.T) {
	t.Parallel()
	for _, cause := range []error{claudecli.ErrAuth, claudecli.ErrUsageCap} {
		st, runID := brokerStore(t)
		p := propose(t, st, runID)
		rt := &hubRunner{st: st, run: runID, err: []error{cause}}
		if _, err := newArchitect(t, st, runID, rt).DecideContract(context.Background(), p); !errors.Is(err, cause) {
			t.Errorf("DecideContract = %v, want %v", err, cause)
		}
		if got, _ := st.PendingContracts(context.Background(), runID); len(got) != 1 {
			t.Errorf("after %v the proposal was decided: %+v", cause, got)
		}
	}
}

func claimOn(t *testing.T, st *store.Store, runID int64, surface string) Claim {
	t.Helper()
	l, err := st.RequestLease(context.Background(), store.Lease{RunID: runID, Surface: surface, TicketKey: "DEV-49", Reason: "the fix needs it"})
	if err != nil {
		t.Fatal(err)
	}
	return Claim{Lease: l, Ticket: Ticket{Key: "DEV-49", Title: "Freeze and pause in one transaction"}}
}

func TestClaimIsGrantedOrRefusedThroughTheHub(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, args, want, reason string
	}{
		{"granted", `{"request":%d,"yes":true,"reason":"nobody holds it"}`, RulingGranted, "nobody holds it"},
		{"refused", `{"request":%d,"yes":false,"reason":"DEV-14 holds it; wait or split the work"}`, RulingRefused, "DEV-14 holds it; wait or split the work"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			st, runID := brokerStore(t)
			cl := claimOn(t, st, runID, "store.api")
			rt := &hubRunner{st: st, run: runID, act: func(int) ([][2]string, string) {
				return [][2]string{{"grant", fmt.Sprintf(c.args, cl.Lease.ID)}}, "done"
			}}
			ru, err := newArchitect(t, st, runID, rt).DecideClaim(ctx, cl)
			if err != nil {
				t.Fatal(err)
			}
			if ru.Decision != c.want || ru.Reason != c.reason {
				t.Errorf("ruling = %+v, want %s: %s", ru, c.want, c.reason)
			}
			checkClaimTold(t, st, runID, rt, cl, c.want, c.reason)
		})
	}
}

// checkClaimTold: the turn was asked about the request, and the builder and
// the decision records were told the ruling.
func checkClaimTold(t *testing.T, st *store.Store, runID int64, rt *hubRunner, cl Claim, want, reason string) {
	t.Helper()
	if p := rt.reqs[0].Prompt; !strings.Contains(p, fmt.Sprintf("request %d", cl.Lease.ID)) || !strings.Contains(p, "the fix needs it") {
		t.Errorf("prompt lacks the request:\n%s", p)
	}
	if got := inboxOf(t, st, runID, hub.BuilderName("DEV-49")); !strings.Contains(got, want) || !strings.Contains(got, reason) {
		t.Errorf("builder's inbox = %q, want the ruling and its reason", got)
	}
	ds, _ := st.ListDecisions(context.Background(), runID)
	if len(ds) != 1 || ds[0].Kind != store.DecisionLease || !strings.Contains(ds[0].Answer, want) {
		t.Errorf("decisions = %+v", ds)
	}
}

// TestClaimOnAHeldSurfaceWaits: the architect grants a claim another ticket
// holds alone, so it waits; the builder is told to end its turn, and the
// decision says the plan missed the surface, naming both tickets.
func TestClaimOnAHeldSurfaceWaits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID := brokerStore(t)
	held, err := st.RequestLease(ctx, store.Lease{RunID: runID, Surface: "store.api", TicketKey: "DEV-48"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLeaseState(ctx, runID, held.ID, store.LeaseGranted, "plan"); err != nil {
		t.Fatal(err)
	}
	cl := claimOn(t, st, runID, "store.api")
	rt := &hubRunner{st: st, run: runID, act: func(int) ([][2]string, string) {
		return [][2]string{{"grant", fmt.Sprintf(`{"request":%d,"yes":true,"reason":"it needs the store"}`, cl.Lease.ID)}}, "Reason: it needs the store"
	}}
	ru, err := newArchitect(t, st, runID, rt).DecideClaim(ctx, cl)
	if err != nil {
		t.Fatal(err)
	}
	if ru.Decision != RulingWaiting || ru.Holder != "DEV-48" {
		t.Errorf("ruling = %+v, want waiting for DEV-48", ru)
	}
	if p := rt.reqs[0].Prompt; !strings.Contains(p, "DEV-48 holds store.api") {
		t.Errorf("prompt does not say who holds the surface:\n%s", p)
	}
	got := inboxOf(t, st, runID, hub.BuilderName("DEV-49"))
	for _, want := range []string{"waits for DEV-48", "commit what you have", "end your turn", "resumes this session"} {
		if !strings.Contains(got, want) {
			t.Errorf("builder's inbox lacks %q:\n%s", want, got)
		}
	}
	ds, _ := st.ListDecisions(ctx, runID)
	if len(ds) != 1 || !strings.Contains(ds[0].Answer, RulingWaiting) ||
		!strings.Contains(ds[0].Reason, "it needs the store. The plan did not give DEV-49 store.api") || !strings.Contains(ds[0].Reason, "one conflict set") ||
		!slices.Equal(ds[0].Tickets, []string{"DEV-49", "DEV-48"}) {
		t.Errorf("decisions = %+v, want waiting, saying the plan missed the surface, on both tickets", ds)
	}
}

func TestUndecidedClaimIsRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID := brokerStore(t)
	cl := claimOn(t, st, runID, "store.api")
	rt := &hubRunner{st: st, run: runID}
	ru, err := newArchitect(t, st, runID, rt).DecideClaim(ctx, cl)
	if err != nil {
		t.Fatal(err)
	}
	if len(rt.reqs) != 2 || ru.Decision != RulingRefused || !ru.ByConductor {
		t.Errorf("turns = %d, ruling = %+v; want two turns, then refused by the conductor", len(rt.reqs), ru)
	}
	leases, _ := st.ListLeases(ctx, runID)
	if leases[0].State != store.LeaseRefused {
		t.Errorf("lease = %+v, want refused", leases[0])
	}
}

func TestClaimOnASurfaceTheArchitectDoesNotOwnIsRefusedWithoutATurn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, runID := brokerStore(t)
	cl := claimOn(t, st, runID, "migrations")
	rt := &hubRunner{st: st, run: runID}
	ru, err := newArchitect(t, st, runID, rt).DecideClaim(ctx, cl)
	if err != nil {
		t.Fatal(err)
	}
	if len(rt.reqs) != 0 || ru.Decision != RulingRefused || !strings.Contains(ru.Reason, "db") {
		t.Errorf("turns = %d, ruling = %+v; want refused at once, naming the db role", len(rt.reqs), ru)
	}
}
