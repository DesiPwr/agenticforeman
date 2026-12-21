package plan

import (
	"context"
	"strings"
	"testing"
)

// The architect found a requirements conflict only a person could
// settle and held the ticket, but nothing reached a person. Both deciders
// are told to put such a decision to a person with ask_person.
// The 4 Dec ORBIT case: a shared tests folder made one additive surface that
// nearly every ticket produced. The architect is told when a surface stays
// additive, and not to make such a folder a surface at all.
func TestArchitectIsToldWhenASurfaceIsAdditive(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, r := openStore(t)
	rt := &fakeRunner{replies: []string{`{"surfaces": [{"name": "a", "paths": ["a/**"]}], "reason": "r"}`}}
	if _, err := newArchitect(t, st, r.ID, rt).ProposeSurfaces(ctx, threeTickets()); err != nil {
		t.Fatalf("ProposeSurfaces: %v", err)
	}
	for name, text := range map[string]string{"brief": architectBrief, "surfaces question": rt.reqs[0].Prompt} {
		for _, want := range []string{
			"Producers of an additive surface may build at the same time",
			"stays additive only while each producer adds new files or entries",
			"Do not make a shared test or docs folder a surface when each ticket only adds its own files there",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not say %q", name, want)
			}
		}
	}
}

func TestBriefsSayHowToPutADecisionToAPerson(t *testing.T) {
	t.Parallel()
	for name, brief := range map[string]string{"architect": architectBrief, "db": dbBrief} {
		for _, want := range []string{"ask_person", "hold", "options", "recommend"} {
			if !strings.Contains(brief, want) {
				t.Errorf("%s brief does not mention %q", name, want)
			}
		}
	}
}
