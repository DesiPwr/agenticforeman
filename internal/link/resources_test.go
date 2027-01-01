package link

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

func resourcesOf(machine string) *workerproto.Resources {
	return &workerproto.Resources{Machine: machine, At: time.Now().UTC().Truncate(time.Second), CPUs: 8, MemoryFreeMB: 4096, MemoryTotalMB: 16384,
		DiskFreeMB: 50000, Power: workerproto.PowerMains, BatteryPercent: -1, Affordable: 2,
		Agents: []workerproto.Share{}, Stacks: []workerproto.Share{}}
}

func TestAWorkerSendsItsResourcesOverTheLink(t *testing.T) {
	f := startConductor(t, store.MachineOnline)
	sent := resourcesOf("ann-mbp")
	if err := f.client(t, f.worker).SendResources(context.Background(), sent); err != nil {
		t.Fatal(err)
	}
	got := f.reports()
	if len(got) != 1 || got[0].machine != "ann-mbp" {
		t.Fatalf("the conductor kept %+v, want ann-mbp's report", got)
	}
	if got[0].r.MemoryFreeMB != 4096 || got[0].r.Affordable != 2 || !got[0].r.At.Equal(sent.At) {
		t.Errorf("kept %+v, want the figures sent", got[0].r)
	}
}

func TestAWorkersResourcesAreRefusedWhenTheyAreNotItsOwn(t *testing.T) {
	f := startConductor(t, store.MachineOnline)
	err := f.client(t, f.worker).SendResources(context.Background(), resourcesOf("bob-mbp"))
	if err == nil || !strings.Contains(err.Error(), "ann-mbp") {
		t.Fatalf("a report for another machine was taken: %v", err)
	}
	if err := f.client(t, newIdentity(t)).SendResources(context.Background(), resourcesOf("ann-mbp")); !errors.Is(err, ErrNoRoute) {
		t.Fatalf("a key no machine joined with was let in: %v", err)
	}
	if len(f.reports()) != 0 {
		t.Errorf("kept %+v", f.reports())
	}
}

func TestAWorkerIsToldWhyTheConductorRefusedItsResources(t *testing.T) {
	f := startConductor(t, store.MachineOnline)
	f.refuse = errors.New("machine ann-mbp is paused for the night")
	err := f.client(t, f.worker).SendResources(context.Background(), resourcesOf("ann-mbp"))
	if err == nil || !strings.Contains(err.Error(), "paused for the night") {
		t.Fatalf("refusal %v does not say why", err)
	}
}

// A conductor older than the report's platform field refuses it by name;
// the worker sends the same report without it, so its figures still arrive.
// Any other refusal is not sent again.
func TestAnOlderConductorIsSentTheReportWithoutThePlatform(t *testing.T) {
	r := resourcesOf("ann-mbp")
	r.OS = "darwin"
	older := &refusesOS{why: `read the report: decode resources: json: unknown field "os"`}
	if err := older.client(t).SendResources(context.Background(), r); err != nil || older.posts != 2 {
		t.Errorf("an older conductor: err %v after %d posts; want the report taken on the second", err, older.posts)
	}
	if r.OS != "darwin" {
		t.Errorf("the caller's report now names platform %q; want it left alone", r.OS)
	}
	other := &refusesOS{why: "read the report: unexpected EOF"}
	if err := other.client(t).SendResources(context.Background(), r); err == nil || other.posts != 1 {
		t.Errorf("another refusal: err %v after %d posts; want it said after one", err, other.posts)
	}
}

// refusesOS answers as a conductor that refuses, saying why, a report
// naming a platform, and takes one that names none.
type refusesOS struct {
	why   string
	posts int
}

func (c *refusesOS) client(t *testing.T) *Client {
	t.Helper()
	f := startConductor(t, store.MachineOnline)
	cl := f.client(t, f.worker)
	cl.http = &http.Client{Transport: c}
	return cl
}

func (c *refusesOS) RoundTrip(req *http.Request) (*http.Response, error) {
	c.posts++
	raw, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, fmt.Errorf("read the report: %w", err)
	}
	w := httptest.NewRecorder()
	if strings.Contains(string(raw), `"os"`) {
		http.Error(w, c.why, http.StatusBadRequest)
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
	return w.Result(), nil
}
