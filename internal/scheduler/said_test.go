package scheduler

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
)

// saidAll is said as one text.
func (r *rig) saidAll(t *testing.T, key string) string {
	t.Helper()
	return strings.Join(r.said(t, key), "\n")
}

// said is what afm keeps of how key went, where the operator reads it: why
// it waits, then each of its timeline events as text, oldest first. None of
// it is said on the ticket.
func (r *rig) said(t *testing.T, key string) []string {
	t.Helper()
	ctx := context.Background()
	var out []string
	if tk, err := r.store.GetTicket(ctx, r.runID, key); err == nil && tk.Waits != "" {
		out = append(out, tk.Waits)
	}
	evs, err := r.store.ListEvents(ctx, r.runID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Subject != key {
			continue
		}
		var fields map[string]any
		if json.Unmarshal([]byte(e.Body), &fields) != nil {
			out = append(out, e.Body)
			continue
		}
		var words []string
		for _, k := range slices.Sorted(maps.Keys(fields)) {
			if s, ok := fields[k].(string); ok {
				words = append(words, s)
			}
		}
		out = append(out, strings.Join(words, " "))
	}
	return out
}
