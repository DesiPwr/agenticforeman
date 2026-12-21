package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

type readyBackend struct {
	*fakeBackend
	name, epic string
}

func (b *readyBackend) ReadyTickets(_ context.Context, name, epic string) (ReadyList, error) {
	b.name, b.epic = name, epic
	return ReadyList{Project: "Billing", Ready: []ReadyTicket{{Key: "T-1", Title: "Invoice API"}}}, nil
}

func TestReadyTicketsOfAProject(t *testing.T) {
	b := &readyBackend{fakeBackend: &fakeBackend{}}
	a := call(t, newTestServer(t, b), "GET", "/projects/afm/ready?epic=Billing%20v2", "")
	if a.code != http.StatusOK {
		t.Fatalf("GET ready = %d %s", a.code, a.body)
	}
	if b.name != "afm" || b.epic != "Billing v2" {
		t.Errorf("asked for %q, %q; want afm and Billing v2", b.name, b.epic)
	}
	for _, want := range []string{`"key":"T-1"`, `"blocked":[]`, `"held":[]`, `"project":"Billing"`} {
		if !strings.Contains(a.body, want) {
			t.Errorf("body lacks %s: %s", want, a.body)
		}
	}
}

func TestReadyTicketsFromAServerThatCannotList(t *testing.T) {
	a := call(t, newTestServer(t, &fakeBackend{}), "GET", "/projects/afm/ready", "")
	if a.code != http.StatusNotFound {
		t.Errorf("GET ready = %d %s, want 404", a.code, a.body)
	}
}
