package api

import (
	"context"
	"net/http"
	"testing"
)

type dropBackend struct {
	*fakeBackend
	run RunRef
	key string
	got DropOptions
}

func (b *dropBackend) DropTicket(_ context.Context, run RunRef, key string, o DropOptions) (DropResult, error) {
	b.run, b.key, b.got = run, key, o
	return DropResult{Ticket: key, RunID: 6, By: o.By, Reason: o.Reason, Was: "held"}, nil
}

// afm drop DEV-1 "<reason>" asks the server to drop the ticket from its
// run; a drop with no reason is refused, as is one on a server that cannot.
func TestDropTicketDropsTheNamedTicket(t *testing.T) {
	b := &dropBackend{fakeBackend: &fakeBackend{}}
	c, err := NewClient(newTestServer(t, b).URL, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.DropTicket(context.Background(), 6, "DEV-1", DropOptions{Reason: "closed as WONT DO", By: "naresh"})
	if err != nil || got.Ticket != "DEV-1" || got.Was != "held" || b.run != 6 || b.key != "DEV-1" || b.got.Reason != "closed as WONT DO" || b.got.By != "naresh" {
		t.Errorf("DropTicket = %+v, %v; backend got run %d %s %+v", got, err, b.run, b.key, b.got)
	}
	if a := call(t, newTestServer(t, b), "POST", "/tickets/DEV-1/drop?run=6", `{"reason": " "}`); a.code != http.StatusBadRequest {
		t.Errorf("a drop with no reason answered %d %s, want 400", a.code, a.body)
	}
	if a := call(t, newTestServer(t, &fakeBackend{}), "POST", "/tickets/DEV-1/drop?run=6", `{"reason": "x"}`); a.code != http.StatusNotFound {
		t.Errorf("a server that cannot drop answered %d", a.code)
	}
}
