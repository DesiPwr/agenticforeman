package plan

import (
	"slices"
	"strings"
	"testing"
)

// gatePlan is XY-4689 and XY-4697's case: each uses a contract the other
// writes, and XY-4700 uses XY-4689's.
func gatePlan() Plan {
	return Derive(nil, []Ticket{
		{Key: "XY-4689", Produces: []string{"orbit.tests"}, Consumes: []string{"orbit.client"}},
		{Key: "XY-4697", Produces: []string{"orbit.client"}, Consumes: []string{"orbit.tests"}},
		{Key: "XY-4700", Consumes: []string{"orbit.tests"}},
	}, map[string]bool{"orbit.tests": true, "orbit.client": true})
}

func TestAContractReleaseEndsTheWaitOfOnlyItsPair(t *testing.T) {
	t.Parallel()
	p := gatePlan()
	got, err := p.WithContractRelease(ContractRelease{Ticket: "XY-4697", Writer: "XY-4689", Why: " XY-4697 only adds tests ", By: "ana"})
	if err != nil {
		t.Fatalf("WithContractRelease: %v", err)
	}
	if !got.ContractReleased("XY-4697", "XY-4689") || got.ContractReleased("XY-4689", "XY-4697") {
		t.Errorf("releases = %+v, want only XY-4697's wait on XY-4689", got.ContractReleases)
	}
	if c := got.ContractOf("XY-4697", "XY-4689"); c != "" {
		t.Errorf("XY-4697 still uses XY-4689's %s contract", c)
	}
	if c := got.ContractOf("XY-4700", "XY-4689"); c == "" {
		t.Error("XY-4700's wait on XY-4689 ended too")
	}
	if slices.Contains(got.MergesAfter("XY-4697"), "XY-4689") {
		t.Errorf("XY-4697 merges after %v, want not XY-4689", got.MergesAfter("XY-4697"))
	}
	if len(got.ContractCycles()) != 0 {
		t.Errorf("cycles = %q, want none once released", got.ContractCycles())
	}
	if p.ContractReleased("XY-4697", "XY-4689") {
		t.Error("releasing changed the plan it was made from")
	}
	text := ContractReleasesText(got)
	for _, want := range []string{"XY-4697 does not wait on XY-4689's orbit.tests contract", "released by the operator ana", "XY-4697 only adds tests)"} {
		if !strings.Contains(text, want) {
			t.Errorf("releases text lacks %q:\n%s", want, text)
		}
	}
	again, err := got.WithContractRelease(ContractRelease{Ticket: "XY-4697", Writer: "XY-4689", Why: "said again"})
	if err != nil || len(again.ContractReleases) != 1 || again.ContractReleases[0].Why != "said again" {
		t.Errorf("released again: %+v, %v; want one release, replaced", again.ContractReleases, err)
	}
}

func TestAContractReleaseIsRefusedWithoutAWait(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		r    ContractRelease
		want string
	}{
		{name: "no wait", r: ContractRelease{Ticket: "XY-4689", Writer: "XY-4700", Why: "x"}, want: "has no contract wait of XY-4689 on XY-4700"},
		{name: "itself", r: ContractRelease{Ticket: "XY-4689", Writer: "XY-4689", Why: "x"}, want: "two tickets"},
		{name: "no why", r: ContractRelease{Ticket: "XY-4697", Writer: "XY-4689", Why: " "}, want: "say why"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := gatePlan().WithContractRelease(tt.r); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
		})
	}
}
