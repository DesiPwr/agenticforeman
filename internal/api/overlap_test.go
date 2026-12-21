package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

type overlapBackend struct {
	*fakeBackend
	run  RunRef
	opts OverlapOptions
}

func (b *overlapBackend) ClassOverlap(_ context.Context, run RunRef, o OverlapOptions) (OverlapResult, error) {
	b.run, b.opts = run, o
	return OverlapResult{RunID: int64(run), Text: "XY-1 and XY-2 on s: additive"}, nil
}

func TestClassOverlapSendsTheClassOn(t *testing.T) {
	b := &overlapBackend{fakeBackend: &fakeBackend{}}
	a := call(t, newTestServer(t, b), "POST", "/runs/19/plan/overlap",
		`{"tickets":["XY-1","XY-2"],"surface":"s","class":"additive","why":"adds a dialog","by":"ana"}`)
	if a.code != http.StatusOK {
		t.Fatalf("POST overlap = %d %s", a.code, a.body)
	}
	if b.run != 19 || b.opts.Surface != "s" || b.opts.Class != "additive" || b.opts.Why != "adds a dialog" || b.opts.By != "ana" || len(b.opts.Tickets) != 2 {
		t.Errorf("asked %d, %+v; want run 19 and the class", b.run, b.opts)
	}
	if !strings.Contains(a.body, "additive") {
		t.Errorf("body lacks the class: %s", a.body)
	}
}

func TestClassOverlapRefusals(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"no why", `{"tickets":["XY-1","XY-2"],"surface":"s","class":"additive","why":" "}`},
		{"one ticket", `{"tickets":["XY-1"],"surface":"s","class":"additive","why":"w"}`},
		{"no surface", `{"tickets":["XY-1","XY-2"],"class":"additive","why":"w"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := call(t, newTestServer(t, &overlapBackend{fakeBackend: &fakeBackend{}}), "POST", "/runs/19/plan/overlap", tc.body)
			if a.code != http.StatusBadRequest {
				t.Errorf("POST overlap = %d %s, want 400", a.code, a.body)
			}
		})
	}
	a := call(t, newTestServer(t, &fakeBackend{}), "POST", "/runs/19/plan/overlap", `{"tickets":["XY-1","XY-2"],"surface":"s","class":"additive","why":"w"}`)
	if a.code != http.StatusNotFound {
		t.Errorf("POST overlap to a server that cannot = %d %s, want 404", a.code, a.body)
	}
}
