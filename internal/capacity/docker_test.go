package capacity

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const mib = 1 << 20

// Docker capped at 7.75 GiB on an operator's Mac, with other containers
// taking 1.4 GiB: a stack peaking at 5.7 GiB fits alone, and a second does not.
func TestCheckDocker(t *testing.T) {
	docker := func(total, used int64) *DockerMemory { return &DockerMemory{Total: total, Used: used} }
	tests := []struct {
		name     string
		need     int64
		docker   *DockerMemory
		starting int
		check    string
		why      string
	}{
		{name: "a stack that fits", need: 5700 * mib, docker: docker(7936*mib, 1434*mib)},
		{name: "a stack that waits", need: 5700 * mib, docker: docker(7936*mib, 1434*mib+5700*mib),
			check: CheckDocker, why: "Docker would have"},
		{name: "the reason names the stack's need and Docker's use", need: 5700 * mib, docker: docker(7936*mib, 7000*mib),
			check: CheckDocker, why: "of 7.8 GiB"},
		{name: "stacks started since the reading count", need: 2 * gib, docker: docker(8*gib, 2*gib), starting: 2,
			check: CheckDocker},
		{name: "the margin is kept", need: 6 * gib, docker: docker(8*gib, 2*gib-256*mib), check: CheckDocker, why: "margin"},
		{name: "no stack need takes a sandbox's", docker: docker(8*gib, 7*gib), check: CheckDocker},
		{name: "Docker not read is not checked", need: 100 * gib},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := limits()
			l.StackMemory, l.DockerMargin = tt.need, 512*mib
			v := l.Check(Reading{FreeMemory: Unknown, Load: Unknown, Docker: tt.docker}, 0, tt.starting)
			if v.Check != tt.check || !strings.Contains(v.Reason, tt.why) {
				t.Errorf("Check = %+v, want check %q saying %q", v, tt.check, tt.why)
			}
		})
	}
}

type fakeDocker struct {
	m   DockerMemory
	err error
}

func (f fakeDocker) ReadDocker(context.Context) (DockerMemory, error) { return f.m, f.err }

func TestGateReadsDocker(t *testing.T) {
	unsupported := fakeMachine{err: errors.ErrUnsupported}
	tests := []struct {
		name   string
		docker DockerReader
		peak   int64
		check  string
		why    string
	}{
		{name: "a stack that fits", docker: fakeDocker{m: DockerMemory{Total: 8 * gib, Used: gib}}},
		{name: "a stack that waits", docker: fakeDocker{m: DockerMemory{Total: 8 * gib, Used: 5 * gib}}, check: CheckDocker},
		{name: "a measured peak larger than the stated need counts", peak: 6 * gib,
			docker: fakeDocker{m: DockerMemory{Total: 8 * gib, Used: 2 * gib}}, check: CheckDocker, why: "6.0 GiB"},
		{name: "a failed reading waits and says why", docker: fakeDocker{err: errors.New("docker info: boom")},
			check: CheckDocker, why: "docker info: boom"},
		{name: "no Docker reader is not checked"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := limits()
			l.StackMemory, l.DockerMargin = 3*gib, 512*mib
			g := &Gate{Limits: l, Machine: unsupported, Docker: tt.docker,
				StackPeak: func(context.Context) int64 { return tt.peak }}
			v := g.Check(context.Background(), 0, 0)
			if v.Check != tt.check || !strings.Contains(v.Reason, tt.why) {
				t.Errorf("Check = %+v, want check %q saying %q", v, tt.check, tt.why)
			}
		})
	}
}

func TestWithDefaultsSetsADockerMargin(t *testing.T) {
	if l := (Limits{}).WithDefaults(1); l.DockerMargin != DefaultDockerMargin {
		t.Errorf("DockerMargin = %d, want %d", l.DockerMargin, DefaultDockerMargin)
	}
}
