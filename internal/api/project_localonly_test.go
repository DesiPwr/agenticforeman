package api

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// A project without a pack keeps its local-only checks itself, as
// ci_local_only, changed like its checks and listed in its history; an
// empty list clears them.
func TestAProjectKeepsItsLocalOnlyChecks(t *testing.T) {
	p := fakeProject()
	got, by, err := applyProjectUpdate(p, []byte(`{"by":"ann","ci_local_only":["make e2e"," make smoke "]}`))
	if err != nil || by != "ann" {
		t.Fatalf("applyProjectUpdate = %v, %q", err, by)
	}
	if want := []string{"make e2e", "make smoke"}; !slices.Equal(got.Options.CILocalOnly, want) {
		t.Fatalf("local-only checks = %q, want %q", got.Options.CILocalOnly, want)
	}
	if p.Options.CILocalOnly != nil {
		t.Errorf("the project read keeps %q, want its own none", p.Options.CILocalOnly)
	}
	want := []SettingChange{{Field: "ci_local_only", From: "[]", To: `["make e2e" "make smoke"]`}}
	if ch := p.Changes(got); fmt.Sprint(ch) != fmt.Sprint(want) {
		t.Errorf("Changes = %+v, want %+v", ch, want)
	}
	cleared, _, err := applyProjectUpdate(got, []byte(`{"by":"ann","ci_local_only":[]}`))
	if err != nil || len(cleared.Options.CILocalOnly) != 0 {
		t.Fatalf("clear: %v, local-only checks %q, want none", err, cleared.Options.CILocalOnly)
	}
	for body, reason := range map[string]string{
		`{"by":"ann","ci_local_only":"make e2e"}`:       "list",
		`{"by":"ann","ci_local_only":["make e2e"," "]}`: "empty",
	} {
		_, _, err := applyProjectUpdate(p, []byte(body))
		fe, ok := AsFieldError(err)
		if !ok || fe.Field != "ci_local_only" || !strings.Contains(fe.Reason, reason) {
			t.Errorf("%s: err = %v, want ci_local_only refused with %q", body, err, reason)
		}
	}
}
