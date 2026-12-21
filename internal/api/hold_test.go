package api

import (
	"context"
	"net/http"
	"testing"
)

type holdBackend struct {
	*fakeBackend
	run RunRef
	key string
	got HoldOptions
}

func (b *holdBackend) HoldTicket(_ context.Context, run RunRef, key string, o HoldOptions) (HoldResult, error) {
	b.run, b.key, b.got = run, key, o
	return HoldResult{Ticket: key, RunID: 6, By: o.By, Reason: o.Reason, Was: "building"}, nil
}

// afm hold DEV-1 "<reason>" asks the server to hold the ticket in its run;
// a hold with no reason is refused, as is one on a server that cannot.
func TestHoldTicketHoldsTheNamedTicket(t *testing.T) {
	b := &holdBackend{fakeBackend: &fakeBackend{}}
	c, err := NewClient(newTestServer(t, b).URL, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.HoldTicket(context.Background(), 6, "DEV-1", HoldOptions{Reason: "wrong approach", By: "naresh"})
	if err != nil || got.Ticket != "DEV-1" || got.Was != "building" || b.run != 6 || b.key != "DEV-1" || b.got.Reason != "wrong approach" || b.got.By != "naresh" {
		t.Errorf("HoldTicket = %+v, %v; backend got run %d %s %+v", got, err, b.run, b.key, b.got)
	}
	if a := call(t, newTestServer(t, b), "POST", "/tickets/DEV-1/hold?run=6", `{"reason": " "}`); a.code != http.StatusBadRequest {
		t.Errorf("a hold with no reason answered %d %s, want 400", a.code, a.body)
	}
	if a := call(t, newTestServer(t, &fakeBackend{}), "POST", "/tickets/DEV-1/hold?run=6", `{"reason": "x"}`); a.code != http.StatusNotFound {
		t.Errorf("a server that cannot hold answered %d", a.code)
	}
}
