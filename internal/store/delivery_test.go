package store

import (
	"context"
	"errors"
	"testing"
)

func TestDeliveryIsKeptApartFromReading(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	other := mustCreateRun(t, s)

	m, err := s.SendMessage(ctx, Message{RunID: run.ID, From: "architect", To: "builder-DEV-1", Kind: KindBlocking, Body: "use v2"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Undelivered(ctx, run.ID, "builder-DEV-1")
	if err != nil || len(got) != 1 || got[0].ID != m.ID {
		t.Fatalf("Undelivered = %+v, %v; want the new message", got, err)
	}
	if err := s.MarkDelivered(ctx, other.ID, m.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("MarkDelivered from another run = %v, want ErrNotFound", err)
	}
	if err := s.MarkDelivered(ctx, run.ID, m.ID); err != nil {
		t.Fatalf("MarkDelivered: %v", err)
	}
	if got, _ := s.Undelivered(ctx, run.ID, "builder-DEV-1"); len(got) != 0 {
		t.Errorf("Undelivered after delivery = %+v, want empty", got)
	}
	// Delivered is not read: a blocking message stays in the inbox until the
	// agent acknowledges it.
	inbox, err := s.Inbox(ctx, run.ID, "builder-DEV-1")
	if err != nil || len(inbox) != 1 || !inbox[0].DeliveredAt.Equal(fixedNow) || !inbox[0].ReadAt.IsZero() {
		t.Fatalf("Inbox after delivery = %+v, %v; want it unread and delivered", inbox, err)
	}

	// A read message is not delivered again.
	m2, _ := s.SendMessage(ctx, Message{RunID: run.ID, From: "architect", To: "builder-DEV-1", Kind: KindInfo, Body: "fyi"})
	if err := s.MarkRead(ctx, run.ID, m2.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Undelivered(ctx, run.ID, "builder-DEV-1"); len(got) != 0 {
		t.Errorf("Undelivered = %+v, want a read message left out", got)
	}
}

func TestListSubjectEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	other := mustCreateRun(t, s)

	appendEv := func(runID int64, kind, subject string) Event {
		t.Helper()
		e, err := s.AppendEvent(ctx, Event{RunID: runID, Kind: kind, Subject: subject, Body: "b"})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	first := appendEv(run.ID, "stop_blocked", "builder-DEV-1")
	appendEv(run.ID, "stop_blocked", "builder-DEV-2")   // another agent
	appendEv(run.ID, "delivered", "builder-DEV-1")      // another kind
	appendEv(other.ID, "stop_allowed", "builder-DEV-1") // another run
	second := appendEv(run.ID, "stop_allowed", "builder-DEV-1")

	got, err := s.ListSubjectEvents(ctx, run.ID, "builder-DEV-1", "stop_blocked", "stop_allowed")
	if err != nil {
		t.Fatalf("ListSubjectEvents: %v", err)
	}
	if len(got) != 2 || got[0].ID != first.ID || got[1].ID != second.ID {
		t.Errorf("ListSubjectEvents = %+v, want events %d then %d only", got, first.ID, second.ID)
	}
	if got, err := s.ListSubjectEvents(ctx, run.ID, "builder-DEV-1"); err != nil || len(got) != 0 {
		t.Errorf("ListSubjectEvents with no kinds = %+v, %v; want none", got, err)
	}
}

func TestLastSubjectEvent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	other := mustCreateRun(t, s)
	if _, err := s.LastSubjectEvent(ctx, run.ID, "run", "resources_sampled"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LastSubjectEvent with none = %v, want ErrNotFound", err)
	}
	var want Event
	for _, e := range []Event{
		{RunID: run.ID, Kind: "resources_sampled", Subject: "run", Body: "1"},
		{RunID: run.ID, Kind: "resources_sampled", Subject: "run", Body: "2"},
		{RunID: run.ID, Kind: "tool_call", Subject: "run"},           // another kind
		{RunID: other.ID, Kind: "resources_sampled", Subject: "run"}, // another run
		{RunID: run.ID, Kind: "resources_sampled", Subject: "DEV-1"}, // another subject
	} {
		got, err := s.AppendEvent(ctx, e)
		if err != nil {
			t.Fatal(err)
		}
		if e.Body == "2" {
			want = got
		}
	}
	got, err := s.LastSubjectEvent(ctx, run.ID, "run", "resources_sampled")
	if err != nil || got.ID != want.ID || got.Body != "2" {
		t.Errorf("LastSubjectEvent = %+v, %v; want event %d", got, err, want.ID)
	}
}

func TestListKindEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	other := mustCreateRun(t, s)
	var want []int64
	for _, e := range []Event{
		{RunID: run.ID, Kind: "builder_question", Subject: "DEV-1"},
		{RunID: run.ID, Kind: "tool_call", Subject: "DEV-1"},          // another kind
		{RunID: other.ID, Kind: "builder_question", Subject: "DEV-1"}, // another run
		{RunID: run.ID, Kind: "question_raised", Subject: "DEV-2"},
	} {
		got, err := s.AppendEvent(ctx, e)
		if err != nil {
			t.Fatal(err)
		}
		if e.RunID == run.ID && e.Kind != "tool_call" {
			want = append(want, got.ID)
		}
	}
	got, err := s.ListKindEvents(ctx, run.ID, "builder_question", "question_raised")
	if err != nil {
		t.Fatalf("ListKindEvents: %v", err)
	}
	if len(got) != 2 || got[0].ID != want[0] || got[1].ID != want[1] {
		t.Errorf("ListKindEvents = %+v, want events %v only", got, want)
	}
	if got, err := s.ListKindEvents(ctx, run.ID); err != nil || len(got) != 0 {
		t.Errorf("ListKindEvents with no kinds = %+v, %v; want none", got, err)
	}
}

func TestLastEventID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	other := mustCreateRun(t, s)

	if id, err := s.LastEventID(ctx, run.ID); err != nil || id != 0 {
		t.Errorf("LastEventID of an empty run = %d, %v; want 0", id, err)
	}
	e, err := s.AppendEvent(ctx, Event{RunID: run.ID, Kind: "k", Subject: "s", Body: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendEvent(ctx, Event{RunID: other.ID, Kind: "k", Subject: "s", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	if id, err := s.LastEventID(ctx, run.ID); err != nil || id != e.ID {
		t.Errorf("LastEventID = %d, %v; want %d, not the other run's", id, err, e.ID)
	}
}
