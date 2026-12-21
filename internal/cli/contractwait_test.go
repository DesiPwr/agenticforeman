package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

type releaseBackend struct {
	*apiBackend
	run  api.RunRef
	opts []api.ContractReleaseOptions
}

func (b *releaseBackend) ReleaseContractWait(_ context.Context, run api.RunRef, o api.ContractReleaseOptions) (api.OverlapResult, error) {
	b.run, b.opts = run, append(b.opts, o)
	return api.OverlapResult{RunID: 19, Text: "\nContract waits released:\n  XY-4697 does not wait on XY-4689's orbit.tests contract (released by the operator ana: only adds tests)\n"}, nil
}

func TestPlanContractWaitSendsTheOperatorsRelease(t *testing.T) {
	b := &releaseBackend{apiBackend: &apiBackend{}}
	a, stdout, stderr := apiApp(t, b)
	args := []string{"plan", "contract-wait", "--release", "XY-4697", "XY-4689", "--why", "only adds tests", "--run", "19"}
	if code := a.Run(context.Background(), args); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if len(b.opts) != 1 || b.run != 19 {
		t.Fatalf("calls = %+v to run %d, want one to run 19", b.opts, b.run)
	}
	if o := b.opts[0]; o.Ticket != "XY-4697" || o.Writer != "XY-4689" || o.Why != "only adds tests" || o.By == "" {
		t.Errorf("sent %+v, want the ticket, writer, why and who", o)
	}
	if !strings.Contains(stdout.String(), "Released XY-4697's wait on XY-4689 in run 19") || !strings.Contains(stdout.String(), "released by the operator") {
		t.Errorf("stdout %q does not show the release", stdout.String())
	}
}

func TestPlanContractWaitUsage(t *testing.T) {
	for _, args := range [][]string{
		{"plan", "contract-wait", "XY-1", "XY-2", "--why", "w"},
		{"plan", "contract-wait", "--release", "XY-1", "--why", "w"},
		{"plan", "contract-wait", "--release", "XY-1", "XY-2"},
		{"plan", "contract-wait", "--release", "XY-1", "XY-2", "XY-3", "--why", "w"},
	} {
		b := &releaseBackend{apiBackend: &apiBackend{}}
		a, _, stderr := apiApp(t, b)
		if code := a.Run(context.Background(), args); code != exitUsage {
			t.Errorf("%v: exit %d, want usage; stderr %q", args, code, stderr.String())
		}
		if len(b.opts) != 0 {
			t.Errorf("%v: sent %+v, want nothing", args, b.opts)
		}
	}
}
