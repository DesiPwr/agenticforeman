package app

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// readyFixture is reviewFixture with #8 approved and clean: ready to merge.
func readyFixture(t *testing.T) *backendFixture {
	t.Helper()
	f := reviewFixture(t)
	f.prs.setDecision(8, "APPROVED")
	f.prs.mu.Lock()
	p := f.prs.pulls[8]
	p.MergeState = "clean"
	f.prs.pulls[8] = p
	f.prs.mu.Unlock()
	return f
}

// fixRoundOn puts the fixture's DEV-28 in a CI fix round on its pull
// request #8, as the run does when the CI step fails a criterion.
func fixRoundOn(t *testing.T, f *backendFixture) {
	t.Helper()
	ctx := context.Background()
	for _, kind := range []string{scheduler.EventCIFailed, scheduler.EventCIFixRound} {
		if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: kind, Subject: "DEV-28", Body: `{"pr":8,"round":1}`}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: "DEV-28", State: scheduler.StateBuilding, Branch: "afm/dev-28", PR: 8}); err != nil {
		t.Fatal(err)
	}
}

func hasMergeItem(t *testing.T, f *backendFixture, key string) bool {
	t.Helper()
	items, err := f.b.Inbox(context.Background(), api.RunRef(f.run.ID))
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(items, func(it api.InboxItem) bool { return it.Kind == "merge" && it.Ticket == key })
}

// While afm runs a CI fix round on a ticket, its inbox has no Merge item,
// and afm merge, its check and the API all refuse, naming the round and
// saying to wait or merge anyway with --stop-running. Nothing merges.
func TestAMergeWhileAFixRoundRunsIsRefused(t *testing.T) {
	t.Parallel()
	f := readyFixture(t)
	ctx := context.Background()
	if !hasMergeItem(t, f, "DEV-28") {
		t.Fatal("DEV-28 shows no Merge item while ready in review; the test cannot tell it go")
	}
	fixRoundOn(t, f)
	if hasMergeItem(t, f, "DEV-28") {
		t.Error("the inbox offers Merge for DEV-28 while its fix round runs")
	}

	pr, err := f.b.MergeCheck(ctx, api.Latest, "DEV-28", "")
	if err != nil {
		t.Fatal(err)
	}
	if pr.Running != "CI fix round 1" || pr.Ready || len(pr.Waits) == 0 || !strings.Contains(pr.Waits[0], "CI fix round 1 is running") {
		t.Errorf("check = running %q, ready %v, waits %v; want the round named first and not ready", pr.Running, pr.Ready, pr.Waits)
	}

	for _, o := range []api.MergeOptions{{By: "naresh"}, {By: "naresh", Unconfirmed: true}} {
		_, err := f.b.Merge(ctx, api.Latest, "DEV-28", o)
		if !errors.Is(err, api.ErrConflict) {
			t.Fatalf("merge (unconfirmed %v) = %v, want refused", o.Unconfirmed, err)
		}
		for _, want := range []string{"CI fix round 1 is running", "wait for it to finish", "afm merge DEV-28 --stop-running"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("refusal (unconfirmed %v) %q lacks %q", o.Unconfirmed, err, want)
			}
		}
	}
	if len(f.prs.merges) != 0 {
		t.Errorf("merged %v while the fix round ran", f.prs.merges)
	}
}

// With --stop-running, afm merge asks the run to stop the round, waits
// until the run says it has, then merges; the run's answer records the
// stop.
func TestAMergeWithStopRunningStopsTheRoundFirst(t *testing.T) {
	t.Parallel()
	f := readyFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), waitLimit)
	defer cancel()
	fixRoundOn(t, f)
	go actAsRun(ctx, t, f, "DEV-28")

	res, err := f.b.Merge(ctx, api.Latest, "DEV-28", api.MergeOptions{By: "naresh", StopRunning: true})
	if err != nil {
		t.Fatalf("merge --stop-running: %v", err)
	}
	if res.PR != 8 || !slices.Equal(f.prs.merges, []int{8}) {
		t.Errorf("merged %v (result #%d), want #8", f.prs.merges, res.PR)
	}
	asked, err := f.st.ListSubjectEvents(ctx, f.run.ID, "DEV-28", scheduler.EventMergeStopAsked)
	if err != nil || len(asked) != 1 {
		t.Fatalf("merge stops asked = %+v, %v; want one", asked, err)
	}
	var m scheduler.MergeStop
	if err := json.Unmarshal([]byte(asked[0].Body), &m); err != nil || m.By != "naresh" || m.Running != "CI fix round 1" {
		t.Errorf("asked %s, want by naresh for CI fix round 1", asked[0].Body)
	}
}

// A run that does not stop the round in time leaves the pull request
// unmerged, and afm merge says so.
func TestAMergeWithStopRunningMergesNothingUntilTheRunStopsIt(t *testing.T) {
	t.Parallel()
	f := readyFixture(t)
	f.b.cfg.StopWait = 50 * time.Millisecond
	fixRoundOn(t, f)
	_, err := f.b.Merge(context.Background(), api.Latest, "DEV-28", api.MergeOptions{By: "naresh", StopRunning: true})
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "has not stopped") {
		t.Fatalf("merge = %v, want refused as the run has not stopped it", err)
	}
	if len(f.prs.merges) != 0 {
		t.Errorf("merged %v before the round stopped", f.prs.merges)
	}
}

// actAsRun answers the first merge stop asked for key as the run does: the
// ticket waits on its pull request again and the stop is recorded.
func actAsRun(ctx context.Context, t *testing.T, f *backendFixture, key string) {
	for ctx.Err() == nil {
		evs, err := f.st.ListSubjectEvents(ctx, f.run.ID, key, scheduler.EventMergeStopAsked)
		if err != nil || len(evs) == 0 {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		var m scheduler.MergeStop
		if err := json.Unmarshal([]byte(evs[0].Body), &m); err != nil {
			t.Errorf("merge stop body: %v", err)
			return
		}
		m.Asked, m.Stopped = evs[0].ID, true
		body, _ := json.Marshal(m)
		if err := f.st.SaveTicket(ctx, store.Ticket{RunID: f.run.ID, Key: key, State: scheduler.StateReview, Branch: "afm/dev-28", PR: 8}); err != nil {
			t.Errorf("save: %v", err)
		}
		if _, err := f.st.AppendEvent(ctx, store.Event{RunID: f.run.ID, Kind: scheduler.EventStoppedForMerge, Subject: key, Body: string(body)}); err != nil {
			t.Errorf("answer: %v", err)
		}
		return
	}
}
