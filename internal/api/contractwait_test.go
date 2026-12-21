package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

type releaseBackend struct {
	*fakeBackend
	run  RunRef
	opts ContractReleaseOptions
}

func (b *releaseBackend) ReleaseContractWait(_ context.Context, run RunRef, o ContractReleaseOptions) (OverlapResult, error) {
	b.run, b.opts = run, o
	return OverlapResult{RunID: int64(run), Text: "XY-4697 does not wait on XY-4689's orbit.tests contract"}, nil
}

func TestReleaseContractWaitSendsTheReleaseOn(t *testing.T) {
	b := &releaseBackend{fakeBackend: &fakeBackend{}}
	a := call(t, newTestServer(t, b), "POST", "/runs/19/plan/contract-wait",
		`{"ticket":"XY-4697","writer":"XY-4689","why":" only adds tests ","by":"ana"}`)
	if a.code != http.StatusOK {
		t.Fatalf("POST contract-wait = %d %s", a.code, a.body)
	}
	if b.run != 19 || b.opts.Ticket != "XY-4697" || b.opts.Writer != "XY-4689" || b.opts.Why != "only adds tests" || b.opts.By != "ana" {
		t.Errorf("asked %d, %+v; want run 19 and the release", b.run, b.opts)
	}
	if !strings.Contains(a.body, "does not wait on XY-4689") {
		t.Errorf("body lacks the release: %s", a.body)
	}
}

func TestReleaseContractWaitRefusals(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"no why", `{"ticket":"XY-1","writer":"XY-2","why":" "}`},
		{"no writer", `{"ticket":"XY-1","why":"w"}`},
		{"no ticket", `{"writer":"XY-2","why":"w"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := call(t, newTestServer(t, &releaseBackend{fakeBackend: &fakeBackend{}}), "POST", "/runs/19/plan/contract-wait", tc.body)
			if a.code != http.StatusBadRequest {
				t.Errorf("POST contract-wait = %d %s, want 400", a.code, a.body)
			}
		})
	}
	a := call(t, newTestServer(t, &fakeBackend{}), "POST", "/runs/19/plan/contract-wait", `{"ticket":"XY-1","writer":"XY-2","why":"w"}`)
	if a.code != http.StatusNotFound {
		t.Errorf("POST contract-wait to a server that cannot = %d %s, want 404", a.code, a.body)
	}
}
