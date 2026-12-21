package sandbox

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// A stack that fails its health check twice is marked a stack failure, so a
// hold for it is known as afm's fault without reading its text.
func TestCreateMarksAFailedStack(t *testing.T) {
	f := newFixture(t)
	d := &fakeDocker{config: sampleConfig, upFails: 2}
	m := f.stackManager(t, d, Stack{})
	_, err := m.Create(context.Background(), "DEV-2", "x")
	if !errors.Is(err, ErrStack) {
		t.Fatalf("err = %v, want it marked ErrStack", err)
	}
	if errors.Is(err, ErrWorktree) || errors.Is(err, ErrDocker) {
		t.Errorf("err = %v, want only ErrStack", err)
	}
	if !strings.Contains(err.Error(), "stack failed twice") {
		t.Errorf("err = %v, want its text kept", err)
	}
}

// A worktree that cannot be made is marked a worktree failure.
func TestCreateMarksAFailedWorktree(t *testing.T) {
	f := newFixture(t)
	m, err := New(Config{Repo: f.operator, Root: f.root, Base: "main", Remote: "nowhere"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	_, err = m.Create(context.Background(), "DEV-2", "x")
	if !errors.Is(err, ErrWorktree) {
		t.Errorf("err = %v, want it marked ErrWorktree", err)
	}
}

// Docker's daemon out of reach is marked a Docker failure, under whatever
// step met it; any other docker error is not.
func TestDockerDownIsMarked(t *testing.T) {
	tests := []struct {
		stderr string
		want   bool
	}{
		{stderr: "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?", want: true},
		{stderr: "error during connect: open //./pipe/dockerDesktopLinuxEngine: The system cannot find the file specified.", want: true},
		{stderr: "container db is unhealthy"},
	}
	for _, tt := range tests {
		err := dockerFailed(errors.New("exit status 1"), tt.stderr)
		if got := errors.Is(err, ErrDocker); got != tt.want {
			t.Errorf("dockerFailed(%q) docker = %v, want %v", tt.stderr, got, tt.want)
		}
		if !strings.Contains(err.Error(), "exit status 1") {
			t.Errorf("dockerFailed(%q) = %v, want the cause kept", tt.stderr, err)
		}
	}
}
