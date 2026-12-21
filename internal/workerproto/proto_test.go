package workerproto

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

var at = time.Date(2026, 12, 14, 9, 30, 0, 0, time.UTC)

// One of every message, each with every field set, so a field lost on the
// way shows.
var every = []Message{
	&JoinRequest{
		Name: "ann-mbp", Owner: "ann", PublicKey: "ssh-ed25519 AAAA", Fingerprint: "SHA256:fp", Servers: []string{"personal"},
		Slots: 3, Repos: []string{"acme/web"}, Hours: "Mon-Fri 09:00-18:00", AFMVersion: "v0.9.0", PackVersion: "p1",
		Addresses: []string{"10.0.0.2:7070"}, Checks: []Check{{Name: "docker", OK: true, Detail: "27.1"}, {Name: "claude login", OK: false, Detail: "signed out"}},
	},
	&Approval{Machine: "ann-mbp", Approved: true, By: "naresh", Slots: 2, Repos: []string{"acme/web"}, Hours: "Mon-Fri 10:00-17:00", Why: "welcome"},
	&Hello{Machine: "ann-mbp", AFMVersion: "v0.9.0", PackVersion: "p1", Addresses: []string{"10.0.0.2:7070"}, Leases: []string{"L1"}},
	&Heartbeat{Machine: "ann-mbp", At: at, SlotsBusy: 1, Leases: []string{"L1"}},
	&Figures{Machine: "ann-mbp", At: at, SlotsBusy: 1, Load: 1.5, MemoryFreeMB: 4096, DiskFreeMB: 90000, Usage: 0.25, RoundTripMS: 12},
	&WorkRequest{Machine: "ann-mbp", Slots: 2, Repos: []string{"acme/web"}},
	&WorkGrant{
		Lease: "L1", Run: 7, Ticket: Ticket{Key: "DEV-1", Title: "Show the widgets", Criteria: []string{"It lists them"}},
		Brief: "Build DEV-1.", Plan: PlanPart{Repo: "acme/web", Base: "main", Branch: "afm/dev-1", Checks: []string{"make test"},
			Produces: []string{"api"}, Consumes: []string{"db"}, Surfaces: []string{"internal/api"}},
	},
	&EventReport{Lease: "L1", Ticket: "DEV-1", At: at, Event: "builder_started", Detail: "session s1"},
	&Result{Lease: "L1", Ticket: "DEV-1", Outcome: OutcomeDone, Branch: "afm/dev-1", Head: "abc123", Why: "built and pushed"},
	&LeaseRevoked{Lease: "L1", Ticket: "DEV-1", Why: "the machine went offline"},
	&Drop{Machine: "ann-mbp", Why: "removed by naresh"},
	fullResources(),
}

func TestEveryMessageRoundTrips(t *testing.T) {
	t.Parallel()
	kinds := map[Kind]bool{}
	for _, m := range append(append(append([]Message{}, every...), workEvery...), presenceEvery...) {
		t.Run(string(m.Kind()), func(t *testing.T) {
			t.Parallel()
			roundTrip(t, m)
		})
		kinds[m.Kind()] = true
	}
	for k := range Versions {
		if !kinds[k] {
			t.Errorf("message %s has no round-trip case", k)
		}
	}
	if len(Versions) != len(every)+len(workEvery)+len(presenceEvery) {
		t.Errorf("%d messages; want the base names, the resource messages, %d work messages and %d presence messages",
			len(Versions), len(workEvery), len(presenceEvery))
	}
}

// roundTrip encodes m, decodes it back unchanged and checks its envelope
// names its kind and version.
func roundTrip(t *testing.T, m Message) {
	t.Helper()
	raw, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(raw)
	if err != nil {
		t.Fatalf("Decode(%s): %v", raw, err)
	}
	if !reflect.DeepEqual(got, m) {
		t.Errorf("round trip = %+v; want %+v", got, m)
	}
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	if env["kind"] != string(m.Kind()) || env["version"] != float64(Versions[m.Kind()]) {
		t.Errorf("envelope = %v; want kind %s at version %d", env, m.Kind(), Versions[m.Kind()])
	}
}

// Decoding refuses what this afm cannot read rather than guess: a field it
// does not know, in the envelope or the message, a version other than the
// one it speaks, and a kind it has never heard of.
func TestDecodeRefuses(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, raw, want string }{
		{"unknown message field", `{"kind":"heartbeat","version":1,"body":{"machine":"m","slots":2}}`, `unknown field "slots"`},
		{"unknown envelope field", `{"kind":"heartbeat","version":1,"body":{"machine":"m"},"extra":1}`, `unknown field "extra"`},
		{"newer version", `{"kind":"heartbeat","version":2,"body":{"machine":"m"}}`, "version 2"},
		{"no version", `{"kind":"heartbeat","body":{"machine":"m"}}`, "version 0"},
		{"unknown kind", `{"kind":"gossip","version":1,"body":{}}`, `unknown message kind "gossip"`},
		{"not JSON", `heartbeat`, "decode"},
		{"trailing data", `{"kind":"drop","version":1,"body":{}} {}`, "after the message"},
		{"no body", `{"kind":"drop","version":1}`, "no body"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m, err := Decode([]byte(c.raw))
			if err == nil {
				t.Fatalf("Decode(%s) = %+v; want refused", c.raw, m)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v; want it to say %q", err, c.want)
			}
		})
	}
}

func TestEncodeRefusesNil(t *testing.T) {
	t.Parallel()
	if _, err := Encode(nil); err == nil {
		t.Error("Encode(nil) encoded")
	}
}
