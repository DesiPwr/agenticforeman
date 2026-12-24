package cli

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

func (b *apiBackend) MarkCriteriaEditMade(_ context.Context, id int64, by string) (api.CriteriaEditResult, error) {
	return api.CriteriaEditResult{ID: id, Ticket: "DEV-1", By: by}, b.record("made %d %s", id, by)
}

func (b *apiBackend) RetryCriteriaEdit(_ context.Context, id int64, by string) (api.CriteriaEditResult, error) {
	return api.CriteriaEditResult{ID: id, Ticket: "DEV-1", By: by}, b.record("retry %d %s", id, by)
}

func TestInboxMadeAndRetry(t *testing.T) {
	t.Parallel()
	for verb, want := range map[string]string{"made": "marked made", "retry": "edited"} {
		b := &apiBackend{}
		a, stdout, stderr := apiApp(t, b)
		if code := a.Run(context.Background(), []string{"inbox", verb, "3"}); code != exitOK {
			t.Fatalf("%s: exit %d, stderr %q", verb, code, stderr.String())
		}
		if seen := b.seen(); len(seen) != 1 || !strings.HasPrefix(seen[0], fmt.Sprintf("%s 3 ", verb)) {
			t.Errorf("%s: calls = %q, want one %s of edit 3", verb, seen, verb)
		}
		if !strings.Contains(stdout.String(), "DEV-1") || !strings.Contains(stdout.String(), want) {
			t.Errorf("%s: stdout = %q", verb, stdout.String())
		}
		for _, args := range [][]string{{"inbox", verb}, {"inbox", verb, "x"}, {"inbox", verb, "0"}} {
			b := &apiBackend{}
			a, _, _ := apiApp(t, b)
			if code := a.Run(context.Background(), args); code != exitUsage || len(b.seen()) != 0 {
				t.Errorf("%q: exit %d, calls %q; want usage and no call", args, code, b.seen())
			}
		}
	}
}
