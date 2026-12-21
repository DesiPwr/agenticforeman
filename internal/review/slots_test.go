package review

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// fakeSlots records each slot taken and given back, as "take qa DEV-26".
type fakeSlots struct {
	log []string
	err error
}

func (f *fakeSlots) Take(_ context.Context, key, role string) (func(), error) {
	if f.err != nil {
		return nil, f.err
	}
	f.log = append(f.log, "take "+role+" "+key)
	return func() { f.log = append(f.log, "give "+role+" "+key) }, nil
}

// QA and the reviewer each run inside a slot of their role, given back as
// soon as their turn ends, so the builder's fix rounds hold none.
func TestQAAndReviewerRunInsideTheirSlots(t *testing.T) {
	slots := &fakeSlots{}
	agents := &fakeAgents{t: t, reviews: []string{clean}}
	agents.onQA = func(runtime.Request) { slots.log = append(slots.log, "qa runs") }
	i := in(t)
	i.Slots = slots
	if _, err := gate(t, agents, passing()).Run(context.Background(), i); err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := []string{"take qa DEV-26", "qa runs", "give qa DEV-26", "take reviewer DEV-26", "give reviewer DEV-26"}
	if !slices.Equal(slots.log, want) {
		t.Errorf("slots = %q, want %q", slots.log, want)
	}
}

func TestAWaitForASlotThatFailsStopsTheGate(t *testing.T) {
	i := in(t)
	i.Slots = &fakeSlots{err: context.Canceled}
	_, err := gate(t, &fakeAgents{t: t}, passing()).Run(context.Background(), i)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want the slot's error", err)
	}
}
