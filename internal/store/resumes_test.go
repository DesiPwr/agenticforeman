package store

import (
	"context"
	"errors"
	"testing"
)

func TestTakeResumeTakesTheNewestOfTheRepoOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	held, later, elsewhere := newRepoRun(t, s, "o/afm"), newRepoRun(t, s, "o/afm"), newRepoRun(t, s, "o/other")
	if _, err := s.RequestResume(ctx, Resume{RunID: held.ID, TicketKey: "DEV-1", By: "naresh", Note: "first"}); err != nil {
		t.Fatal(err)
	}
	want, err := s.RequestResume(ctx, Resume{RunID: held.ID, TicketKey: "DEV-1", By: "ana", Note: "use the v2 table",
		Reason: "review left must-fix findings", Waits: "waiting for DEV-2 to merge", Session: "sess-1", Ref: "refs/afm/recovery/dev-1/1"})
	if err != nil {
		t.Fatal(err)
	}
	if want.ID == 0 || want.CreatedAt.IsZero() {
		t.Fatalf("RequestResume = %+v, want an ID and a time", want)
	}
	if _, err := s.TakeResume(ctx, elsewhere.ID, "DEV-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("TakeResume in another repo's run: err = %v, want ErrNotFound", err)
	}
	got, err := s.TakeResume(ctx, later.ID, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != want.ID || got.By != "ana" || got.Note != "use the v2 table" || got.Reason != want.Reason ||
		got.Waits != want.Waits || got.Session != "sess-1" || got.Ref != want.Ref || got.RunID != held.ID {
		t.Errorf("TakeResume = %+v, want the newest request %+v", got, want)
	}
	if got.TakenBy != later.ID || got.TakenAt.IsZero() {
		t.Errorf("TakeResume taken by %d at %v, want run %d and a time", got.TakenBy, got.TakenAt, later.ID)
	}
	// The older request is taken with it, so it never resumes the ticket again.
	if _, err := s.TakeResume(ctx, later.ID, "DEV-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("TakeResume again: err = %v, want ErrNotFound", err)
	}
}

func TestResumeMisses(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := newRepoRun(t, s, "o/afm")
	for _, r := range []Resume{
		{RunID: 999, TicketKey: "DEV-1", By: "naresh"},
		{RunID: run.ID, By: "naresh"},
		{RunID: run.ID, TicketKey: "DEV-1"},
	} {
		if _, err := s.RequestResume(ctx, r); err == nil {
			t.Errorf("RequestResume(%+v) = nil error, want one", r)
		}
	}
	if _, err := s.TakeResume(ctx, run.ID, "DEV-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("TakeResume with none asked: err = %v, want ErrNotFound", err)
	}
	if _, err := s.TakeResume(ctx, 999, "DEV-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("TakeResume in no run: err = %v, want ErrNotFound", err)
	}
}

func TestABounceKeepsItsRoundAndPullRequest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	done, later := newRepoRun(t, s, "o/afm"), newRepoRun(t, s, "o/afm")
	if got, err := s.ListResumes(ctx, "DEV-1"); err != nil || len(got) != 0 {
		t.Fatalf("ListResumes with none = %v, %v; want empty", got, err)
	}
	if _, err := s.RequestResume(ctx, Resume{RunID: done.ID, TicketKey: "DEV-1", By: "naresh", Note: "held"}); err != nil {
		t.Fatal(err)
	}
	want, err := s.RequestResume(ctx, Resume{RunID: done.ID, TicketKey: "DEV-1", By: "Tess", Note: "login fails",
		Reason: "QA failed", Session: "sess-1", Round: 1, PR: 41})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.TakeResume(ctx, later.ID, "DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Round != 1 || got.PR != 41 || got.ID != want.ID {
		t.Errorf("TakeResume = %+v, want round 1 of pull request 41", got)
	}
	all, err := s.ListResumes(ctx, "DEV-1")
	if err != nil || len(all) != 2 {
		t.Fatalf("ListResumes = %v, %v; want both", all, err)
	}
	if all[0].Round != 0 || all[1].Round != 1 || all[1].PR != 41 || all[1].TakenBy != later.ID {
		t.Errorf("ListResumes = %+v, want the person's resume then the taken bounce", all)
	}
	for _, r := range []Resume{
		{RunID: done.ID, TicketKey: "DEV-1", By: "Tess", Round: -1},
		{RunID: done.ID, TicketKey: "DEV-1", By: "Tess", PR: -1},
	} {
		if _, err := s.RequestResume(ctx, r); err == nil {
			t.Errorf("RequestResume(%+v) = nil error, want one", r)
		}
	}
}
