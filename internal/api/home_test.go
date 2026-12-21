package api

import (
	"context"
	"errors"
	"testing"
)

type homeBackend struct{ *fakeBackend }

func (homeBackend) Home(context.Context) (Home, error) {
	return Home{Epics: []HomeEpic{{EpicRow: EpicRow{Epic: "SHOP-1", Stage: EpicWaiting},
		NeedsMe: NeedsMe{Count: 1, Items: []NeedItem{{Kind: NeedQuestion, Text: "Which?", Count: 1, Decision: 4}}}}},
		Week: HomeWeek{Weekly: 0.4}}, nil
}

func (homeBackend) HomePulse(context.Context) (string, error) { return "", nil }

func TestHomeRoute(t *testing.T) {
	ts := newTestServer(t, homeBackend{&fakeBackend{}})
	c, err := NewClient(ts.URL, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	h, err := c.Home(context.Background())
	if err != nil || len(h.Epics) != 1 || h.Week.Weekly != 0.4 {
		t.Fatalf("Home = %+v, %v", h, err)
	}
	e := h.Epics[0]
	if e.Epic != "SHOP-1" || e.NeedsMe.Count != 1 || e.NeedsMe.Items[0].Decision != 4 || e.Runs == nil {
		t.Errorf("epic = %+v; want SHOP-1 with its question and an empty runs list", e)
	}
}

func TestHomeIsNotFoundWithoutAHomeBackend(t *testing.T) {
	ts := newTestServer(t, &fakeBackend{})
	c, err := NewClient(ts.URL, testToken, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Home(context.Background()); !errors.Is(err, ErrNotFound) {
		t.Errorf("Home = %v, want not found", err)
	}
}
