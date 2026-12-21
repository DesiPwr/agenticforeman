package hub

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// frozenV1 sets up invoice-api with producer DEV-1 and consumers DEV-2 and
// DEV-3 (DEV-4 consumes migrations only) and freezes v1.
func (f fixture) frozenV1(t *testing.T) *Server {
	t.Helper()
	architect := f.server(t, RoleArchitect, "architect", "")
	producer := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	f.link(t, "DEV-1", "invoice-api", store.RelProduces)
	f.link(t, "DEV-2", "invoice-api", store.RelConsumes)
	f.link(t, "DEV-3", "invoice-api", store.RelConsumes)
	f.link(t, "DEV-4", "migrations", store.RelConsumes)
	call(t, producer, "contract_propose", `{"surface":"invoice-api","text":"GET /invoices\nid int\n"}`)
	call(t, architect, "contract_freeze", `{"surface":"invoice-api","version":1}`)
	return architect
}

type changeResult struct {
	Request     int64    `json:"request"`
	Surface     string   `json:"surface"`
	FromVersion int      `json:"from_version"`
	State       string   `json:"state"`
	ToVersion   int      `json:"to_version"`
	Paused      []string `json:"paused"`
}

func decodeChange(t *testing.T, text string) changeResult {
	t.Helper()
	var out changeResult
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("decode %s: %v", text, err)
	}
	return out
}

func (f fixture) askChange(t *testing.T) changeResult {
	t.Helper()
	consumer := f.server(t, RoleBuilder, "builder-DEV-2", "DEV-2")
	return decodeChange(t, call(t, consumer, "contract_change",
		`{"surface":"invoice-api","change":"add total int","reason":"the list page shows totals"}`))
}

func TestContractChangeRecordsTheRequest(t *testing.T) {
	f := newFixture(t)
	f.frozenV1(t)
	got := f.askChange(t)
	if got.Request == 0 || got.Surface != "invoice-api" || got.FromVersion != 1 || got.State != store.ChangeRequested {
		t.Errorf("contract_change = %+v, want a request against v1, requested", got)
	}
	pending, err := f.st.PendingContractChanges(context.Background(), f.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].TicketKey != "DEV-2" || pending[0].Reason != "the list page shows totals" {
		t.Errorf("pending = %+v, want DEV-2's request with its reason", pending)
	}
	evs := f.eventsOf(t, EventContractChangeRequested)
	if len(evs) != 1 || evs[0].Subject != "DEV-2" || !strings.Contains(evs[0].Body, "add total int") {
		t.Errorf("requested events = %+v, want one about DEV-2 with the change", evs)
	}
	// The producer may ask too.
	producer := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	call(t, producer, "contract_change", `{"surface":"invoice-api","change":"x","reason":"y"}`)
}

func TestContractChangeRefusesBadAsks(t *testing.T) {
	f := newFixture(t)
	f.frozenV1(t)
	callFails(t, f.server(t, RoleBuilder, "builder-x", ""), "contract_change",
		`{"surface":"invoice-api","change":"x","reason":"y"}`, "ticket")
	callFails(t, f.server(t, RoleBuilder, "builder-DEV-4", "DEV-4"), "contract_change",
		`{"surface":"invoice-api","change":"x","reason":"y"}`, "neither consumes nor produces")
	callFails(t, f.server(t, RoleBuilder, "builder-DEV-4", "DEV-4"), "contract_change",
		`{"surface":"migrations","change":"x","reason":"y"}`, "not found")
	callFails(t, f.server(t, RoleBuilder, "builder-DEV-2", "DEV-2"), "contract_change",
		`{"surface":"invoice-api","change":"x"}`, "reason")
	res := f.server(t, RoleQA, "qa-1", "DEV-2").Call(context.Background(), "contract_change", json.RawMessage(`{}`))
	if !res.IsError {
		t.Error("QA called contract_change, want it refused")
	}
}

func TestContractChangeDecideRefuses(t *testing.T) {
	f := newFixture(t)
	architect := f.frozenV1(t)
	req := f.askChange(t)
	callFails(t, architect, "contract_change_decide", `{"request":`+itoa(req.Request)+`,"accept":false}`, "reason")
	got := decodeChange(t, call(t, architect, "contract_change_decide",
		`{"request":`+itoa(req.Request)+`,"accept":false,"reason":"compute totals from the list instead"}`))
	if got.State != store.ChangeRefused {
		t.Errorf("decide = %+v, want refused", got)
	}
	c, err := f.st.ContractChangeByID(context.Background(), f.run.ID, req.Request)
	if err != nil {
		t.Fatal(err)
	}
	if c.State != store.ChangeRefused || c.Decision != "compute totals from the list instead" {
		t.Errorf("stored = %+v, want refused with the alternative", c)
	}
	if ps := f.pauses(t, "DEV-3"); len(ps) != 0 {
		t.Errorf("a refusal paused DEV-3 with %+v, want nothing", ps)
	}
	evs := f.eventsOf(t, EventContractChangeRefused)
	if len(evs) != 1 || evs[0].Subject != "DEV-2" || !strings.Contains(evs[0].Body, "compute totals") ||
		!strings.Contains(evs[0].Body, `"agent":"architect"`) {
		t.Errorf("refused events = %+v, want one about DEV-2 with the alternative, naming who refused", evs)
	}
	callFails(t, architect, "contract_change_decide", `{"request":`+itoa(req.Request)+`,"accept":false,"reason":"again"}`, "refused already")
	callFails(t, architect, "contract_change_decide", `{"request":999,"accept":false,"reason":"x"}`, "not found")
	callFails(t, architect, "contract_change_decide", `{"request":1}`, "accept")
}

func TestContractChangeDecideAcceptsAndPausesEveryConsumer(t *testing.T) {
	f := newFixture(t)
	architect := f.frozenV1(t)
	req := f.askChange(t)
	callFails(t, architect, "contract_change_decide", `{"request":`+itoa(req.Request)+`,"accept":true,"reason":"fine"}`, "text")
	got := decodeChange(t, call(t, architect, "contract_change_decide",
		`{"request":`+itoa(req.Request)+`,"accept":true,"reason":"totals are cheap","text":"GET /invoices\nid int\ntotal int\n"}`))
	if got.State != store.ChangeAccepted || got.ToVersion != 2 || !slices.Equal(got.Paused, []string{"DEV-2", "DEV-3"}) {
		t.Errorf("decide = %+v, want accepted to v2 pausing DEV-2 and DEV-3", got)
	}
	cv, err := f.st.FrozenContract(context.Background(), f.run.ID, "invoice-api")
	if err != nil {
		t.Fatal(err)
	}
	if cv.Version != 2 || cv.Author != RoleArchitect {
		t.Errorf("frozen = v%d by %s, want v2 by the architect", cv.Version, cv.Author)
	}
	for _, ticket := range []string{"DEV-2", "DEV-3"} {
		ps := f.pauses(t, ticket)
		if len(ps) != 1 || ps[0].FromVersion != 1 || ps[0].ToVersion != 2 || !strings.Contains(ps[0].Body, "+ total int") {
			t.Errorf("pauses of %s = %+v, want one v1 to v2 with the difference", ticket, ps)
		}
	}
	if ps := f.pauses(t, "DEV-4"); len(ps) != 0 {
		t.Errorf("DEV-4 was paused with %+v, want nothing: it does not consume invoice-api", ps)
	}
	var paused []string
	for _, e := range f.eventsOf(t, EventContractPaused) {
		paused = append(paused, e.Subject)
	}
	if !slices.Equal(paused, []string{"DEV-2", "DEV-3"}) {
		t.Errorf("contract_paused events are about %v, want DEV-2 and DEV-3", paused)
	}
	evs := f.eventsOf(t, EventContractChangeAccepted)
	if len(evs) != 1 || evs[0].Subject != "DEV-2" || !strings.Contains(evs[0].Body, `"to_version":2`) ||
		!strings.Contains(evs[0].Body, `"agent":"architect"`) {
		t.Errorf("accepted events = %+v, want one about DEV-2 naming v2 and who accepted", evs)
	}
}

func TestContractChangeDecideRefusesAStaleRequest(t *testing.T) {
	f := newFixture(t)
	architect := f.frozenV1(t)
	req := f.askChange(t)
	producer := f.server(t, RoleBuilder, "builder-DEV-1", "DEV-1")
	call(t, producer, "contract_propose", `{"surface":"invoice-api","text":"GET /invoices\nid int\nname string\n"}`)
	call(t, architect, "contract_freeze", `{"surface":"invoice-api","version":2}`)
	got := decodeChange(t, call(t, architect, "contract_change_decide",
		`{"request":`+itoa(req.Request)+`,"accept":true,"reason":"r","text":"GET /invoices\n"}`))
	if got.State != store.ChangeRefused || got.ToVersion != 0 || len(got.Paused) != 0 {
		t.Errorf("a stale accept = %+v, want refused, publishing nothing", got)
	}
	c, err := f.st.ContractChangeByID(context.Background(), f.run.ID, req.Request)
	if err != nil {
		t.Fatal(err)
	}
	if c.State != store.ChangeRefused || !strings.Contains(c.Decision, "made against v1, but v2 is frozen") {
		t.Errorf("a stale accept left the request %+v, want it refused saying the contract moved on", c)
	}
	if cv, _ := f.st.FrozenContract(context.Background(), f.run.ID, "invoice-api"); cv.Version != 2 {
		t.Errorf("frozen = v%d after a stale accept, want v2 still", cv.Version)
	}
	evs := f.eventsOf(t, EventContractChangeRefused)
	if len(evs) != 1 || !strings.Contains(evs[0].Body, "v2 is frozen") {
		t.Errorf("refused events = %+v, want one saying the contract moved on", evs)
	}
	if st := f.changeState(t, "DEV-2"); st != "refused" {
		t.Errorf("DEV-2 contract change state = %q, want refused", st)
	}
}

func (f fixture) changeState(t *testing.T, ticket string) string {
	t.Helper()
	evs, err := f.st.ListSubjectEvents(context.Background(), f.run.ID, ticket, ContractChangeEventKinds...)
	if err != nil {
		t.Fatal(err)
	}
	return ContractChangeState(evs)
}

// The asker DEV-2 consumes the surface too: the new version pauses it, so
// it ends paused, not accepted; each consumer's state moves on once it
// acknowledges its pause.
func TestContractChangeStateFollowsThePauseToItsAcknowledgement(t *testing.T) {
	f := newFixture(t)
	architect := f.frozenV1(t)
	req := f.askChange(t)
	call(t, architect, "contract_change_decide",
		`{"request":`+itoa(req.Request)+`,"accept":true,"reason":"totals are cheap","text":"GET /invoices\nid int\ntotal int\n"}`)
	for _, k := range []string{"DEV-2", "DEV-3"} {
		if st := f.changeState(t, k); st != "paused" {
			t.Errorf("%s contract change state = %q after the accept, want paused", k, st)
		}
	}
	for _, k := range []string{"DEV-2", "DEV-3"} {
		ps := f.pauses(t, k)
		if len(ps) != 1 {
			t.Fatalf("%s pauses = %+v, want one", k, ps)
		}
		call(t, f.server(t, RoleBuilder, "builder-"+k, k), "ack", `{"message":`+itoa(ps[0].MessageID)+`}`)
		if st := f.changeState(t, k); st != "adapted" {
			t.Errorf("%s contract change state = %q after acknowledging, want adapted", k, st)
		}
	}
}

func TestContractChangeState(t *testing.T) {
	ev := func(kind string) store.Event { return store.Event{Kind: kind} }
	acked := func(open int) store.Event {
		return store.Event{Kind: EventContractPauseAcked, Body: `{"message":7,"surface":"api","to_version":2,"open":` + itoa(int64(open)) + `}`}
	}
	cases := []struct {
		name string
		evs  []store.Event
		want string
	}{
		{"none", nil, ""},
		{"requested", []store.Event{ev(EventContractChangeRequested)}, "requested"},
		{"refused", []store.Event{ev(EventContractChangeRequested), ev(EventContractChangeRefused)}, "refused"},
		{"accepted then paused", []store.Event{ev(EventContractChangeRequested), ev(EventContractChangeAccepted), ev(EventContractPaused)}, "paused"},
		{"rebuilding", []store.Event{ev(EventContractPaused), ev(EventContractChangeRebuild)}, "rebuilding"},
		{"other kinds ignored", []store.Event{ev(EventContractChangeAccepted), ev(EventToolCall)}, "accepted"},
		{"paused then acknowledged", []store.Event{ev(EventContractPaused), acked(0)}, "adapted"},
		{"one of two pauses acknowledged", []store.Event{ev(EventContractPaused), ev(EventContractPaused), acked(1)}, "paused"},
		{"acknowledged while rebuilding", []store.Event{ev(EventContractPaused), ev(EventContractChangeRebuild), acked(0)}, "rebuilding"},
		{"rebuilt", []store.Event{ev(EventContractChangeRebuild), acked(0), ev(EventContractChangeRebuilt)}, "rebuilt"},
		{"rebuild stopped", []store.Event{ev(EventContractChangeRebuild), ev(EventContractChangeRebuildStopped)}, "rebuild_stopped"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ContractChangeState(c.evs); got != c.want {
				t.Errorf("ContractChangeState = %q, want %q", got, c.want)
			}
		})
	}
}
