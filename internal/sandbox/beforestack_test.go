package sandbox

import (
	"context"
	"testing"
)

// BeforeStack hears each ticket's stack about to start, before any docker
// command of it, so a stale check-runner image is looked at, and rebuilt
// when the pack allows, before the stack takes it.
func TestBeforeStackRunsBeforeTheStackStarts(t *testing.T) {
	f := newFixture(t)
	d := &fakeDocker{config: sampleConfig}
	m := f.stackManager(t, d, Stack{Files: []string{"compose.yaml"}})
	var heard []string
	var callsThen int
	m.cfg.BeforeStack = func(_ context.Context, key string) {
		heard = append(heard, key)
		callsThen = len(d.commands())
	}
	if _, err := m.Create(context.Background(), "DEV-1", "first"); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if len(heard) != 1 || heard[0] != "DEV-1" || callsThen != 0 {
		t.Errorf("BeforeStack heard %v after %d docker calls; want DEV-1 once, before any", heard, callsThen)
	}
}
