package sandbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// psDocker answers docker ps with its containers and records every call.
type psDocker struct {
	mu     sync.Mutex
	calls  []string
	ps     string
	psErr  error
	rmFail map[string]bool
}

func (p *psDocker) Run(_ context.Context, _ string, args ...string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, strings.Join(args, " "))
	switch {
	case args[0] == "ps":
		return p.ps, p.psErr
	case args[0] == "rm" && p.rmFail[args[len(args)-1]]:
		return "", errors.New("no such container")
	}
	return "", nil
}

// logBuffer keeps what a logger wrote.
type logBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p) //nolint:wrapcheck // a builder never fails
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestStopLeftoverChecksRemovesOnlyThoseNoLiveAfmOwns(t *testing.T) {
	d := &psDocker{ps: strings.Join([]string{
		"afm24-xy-4055-afm-check-1\t101", // its afm has ended
		"afm24-xy-4917-afm-check-2\t102", // its afm has ended, and removing it fails
		"afm7-dev-1-afm-check-3\t200",    // another afm, still running
		"afm9-dev-2-afm-check-4\t",       // no owner: not afm's to judge
	}, "\n") + "\n", rmFail: map[string]bool{"afm24-xy-4917-afm-check-2": true}}
	alive := func(pid int) bool { return pid == 200 }
	var logs logBuffer
	log := slog.New(slog.NewTextHandler(&logs, nil))

	got := stopLeftoverChecks(context.Background(), d, alive, log)

	if want := []string{"afm24-xy-4055-afm-check-1"}; !slices.Equal(got, want) {
		t.Errorf("stopped %q, want %q", got, want)
	}
	want := []string{
		`ps -a --filter label=` + ownerLabel + ` --format {{.Names}}	{{.Label "` + ownerLabel + `"}}`,
		"rm -f afm24-xy-4055-afm-check-1",
		"rm -f afm24-xy-4917-afm-check-2",
	}
	if !slices.Equal(d.calls, want) {
		t.Errorf("docker calls:\n%q\nwant\n%q", d.calls, want)
	}
	out := logs.String()
	for _, name := range []string{"afm24-xy-4055-afm-check-1", "afm24-xy-4917-afm-check-2"} {
		if !strings.Contains(out, name) {
			t.Errorf("log does not name %s:\n%s", name, out)
		}
	}
	if strings.Contains(out, "afm7-dev-1-afm-check-3") {
		t.Errorf("log names a live afm's check:\n%s", out)
	}
}

func TestStopLeftoverChecksThatCannotListLogsAndGoesOn(t *testing.T) {
	d := &psDocker{psErr: errors.New("Cannot connect to the Docker daemon")}
	var logs logBuffer
	got := stopLeftoverChecks(context.Background(), d, func(int) bool { return false }, slog.New(slog.NewTextHandler(&logs, nil)))
	if len(got) != 0 || len(d.calls) != 1 {
		t.Errorf("stopped %q with calls %q, want only the list", got, d.calls)
	}
	if !strings.Contains(logs.String(), "Cannot connect") {
		t.Errorf("log does not say why: %s", logs.String())
	}
}

func TestStopLeftoverChecksSparesThisProcess(t *testing.T) {
	d := &psDocker{ps: fmt.Sprintf("afm1-dev-1-afm-check-1\t%d\n", os.Getpid())}
	if got := StopLeftoverChecks(context.Background(), d, nil); len(got) != 0 {
		t.Errorf("stopped %q, a check of this very process", got)
	}
}

func TestStackCheckCancelledRemovesItsContainerAndKeepsTheStack(t *testing.T) {
	d := &fakeDocker{config: sampleConfig, checkBlock: true}
	rec := &recorder{}
	m, sb := runnerManager(t, d, rec)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)

	got, err := m.StackCheck(ctx, sb.Key, "integration", "go test ./...", "gate", time.Hour)
	if err != nil {
		t.Fatalf("StackCheck: %v", err)
	}
	if got.Passed || got.Exit != -1 || !strings.Contains(got.Output, "cancelled before it finished") {
		t.Errorf("result = %+v, want a failure that says it was cancelled", got)
	}
	calls := d.commands()
	container := "afm17-dev-1-afm-check-1795000000000000000"
	if calls[len(calls)-1] != "docker rm -f "+container {
		t.Errorf("last docker call = %q, want the check's container removed", calls[len(calls)-1])
	}
	if count(calls, "afm17-dev-1 down") > 0 || count(calls, "afm17-dev-1 stop") > 0 {
		t.Errorf("docker calls %q stop the stack's services, which a continued run reuses", calls)
	}
	var rc CheckRun
	rec.last(t, EventStackCheck, &rc)
	if rc.Passed || !strings.Contains(rc.Output, "cancelled before it finished") {
		t.Errorf("recorded %+v, want the check recorded as cancelled", rc)
	}
}

// A check's container is known by its name, whatever its stack's project.
func TestCheckProject(t *testing.T) {
	t.Parallel()
	for container, want := range map[string]string{
		checkContainer("afm17-dev-1", time.Unix(1795000000, 0)): "afm17-dev-1",
		"afm17-acme-web-dev-1-afm-check-2":                      "afm17-acme-web-dev-1",
		"afm17-dev-1-afm-ns-1":                                  "",
		"afm17-dev-1-afm-check-run":                             "",
		"-afm-check-1":                                          "",
	} {
		if got, ok := CheckProject(container); got != want || ok != (want != "") {
			t.Errorf("CheckProject(%q) = %q, %v; want %q", container, got, ok, want)
		}
	}
}
