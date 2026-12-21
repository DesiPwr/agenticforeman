package store

import (
	"context"
	"os"
	"testing"
)

func TestCheckGroupsAreRecordedUntilRemovedByTheirConductor(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s).ID

	mine, err := s.AddCheckGroup(ctx, CheckGroup{PGID: 101, RunID: run, Dir: "/w/dev-1"})
	if err != nil {
		t.Fatalf("AddCheckGroup: %v", err)
	}
	if mine.Conductor != os.Getpid() || mine.StartedAt.IsZero() {
		t.Errorf("AddCheckGroup = %+v, want this process as conductor and a start time", mine)
	}
	if _, err := s.AddCheckGroup(ctx, CheckGroup{PGID: 102, RunID: run, Dir: "/w/dev-2", Conductor: 7}); err != nil {
		t.Fatalf("AddCheckGroup: %v", err)
	}
	// Another conductor's removal leaves the record.
	if err := s.RemoveCheckGroup(ctx, 102, os.Getpid()); err != nil {
		t.Fatalf("RemoveCheckGroup: %v", err)
	}
	if err := s.RemoveCheckGroup(ctx, 101, os.Getpid()); err != nil {
		t.Fatalf("RemoveCheckGroup: %v", err)
	}
	got, err := s.ListCheckGroups(ctx)
	if err != nil {
		t.Fatalf("ListCheckGroups: %v", err)
	}
	if len(got) != 1 || got[0].PGID != 102 || got[0].Dir != "/w/dev-2" || got[0].Conductor != 7 || got[0].RunID != run {
		t.Errorf("ListCheckGroups = %+v, want only group 102 of conductor 7", got)
	}
}

func TestAddCheckGroupReplacesAStaleRecordOfTheSameGroup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s).ID
	if _, err := s.AddCheckGroup(ctx, CheckGroup{PGID: 101, RunID: run, Dir: "/old", Conductor: 7}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddCheckGroup(ctx, CheckGroup{PGID: 101, RunID: run, Dir: "/new"}); err != nil {
		t.Fatalf("AddCheckGroup over a stale record: %v", err)
	}
	got, err := s.ListCheckGroups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Dir != "/new" || got[0].Conductor != os.Getpid() {
		t.Errorf("ListCheckGroups = %+v, want the new record only", got)
	}
}
