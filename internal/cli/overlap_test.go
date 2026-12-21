package cli

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

type overlapBackend struct {
	*apiBackend
	run  api.RunRef
	opts []api.OverlapOptions
}

func (b *overlapBackend) ClassOverlap(_ context.Context, run api.RunRef, o api.OverlapOptions) (api.OverlapResult, error) {
	b.run, b.opts = run, append(b.opts, o)
	return api.OverlapResult{RunID: 19, Text: "\nOverlaps (tickets sharing a surface):\n  XY-4077 and XY-4080 on desk.screen: additive (classed by the operator ana: note forms)\n"}, nil
}

func TestPlanOverlapSendsTheOperatorsClass(t *testing.T) {
	b := &overlapBackend{apiBackend: &apiBackend{}}
	a, stdout, stderr := apiApp(t, b)
	args := []string{"plan", "overlap", "XY-4077", "XY-4080", "--surface", "desk.screen", "--class", "additive", "--why", "note forms", "--run", "19"}
	if code := a.Run(context.Background(), args); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if len(b.opts) != 1 || b.run != 19 {
		t.Fatalf("calls = %+v to run %d, want one to run 19", b.opts, b.run)
	}
	o := b.opts[0]
	if !slices.Equal(o.Tickets, []string{"XY-4077", "XY-4080"}) || o.Surface != "desk.screen" || o.Class != "additive" || o.Why != "note forms" {
		t.Errorf("sent %+v, want the pair, surface, class and why", o)
	}
	if !strings.Contains(stdout.String(), "Classed the overlap in run 19") || !strings.Contains(stdout.String(), "additive (classed by the operator") {
		t.Errorf("stdout %q does not show the class", stdout.String())
	}
}

func TestPlanOverlapUsage(t *testing.T) {
	for _, args := range [][]string{
		{"plan", "overlap", "XY-1", "--surface", "s", "--class", "additive", "--why", "w"},
		{"plan", "overlap", "XY-1", "XY-2", "--class", "additive", "--why", "w"},
		{"plan", "overlap", "XY-1", "XY-2", "--surface", "s", "--class", "maybe", "--why", "w"},
		{"plan", "overlap", "XY-1", "XY-2", "--surface", "s", "--class", "additive"},
	} {
		b := &overlapBackend{apiBackend: &apiBackend{}}
		a, _, stderr := apiApp(t, b)
		if code := a.Run(context.Background(), args); code != exitUsage {
			t.Errorf("%v: exit %d, want usage; stderr %q", args, code, stderr.String())
		}
		if len(b.opts) != 0 {
			t.Errorf("%v: sent %+v, want nothing", args, b.opts)
		}
	}
}
