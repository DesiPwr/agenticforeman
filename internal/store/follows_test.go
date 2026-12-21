package store

import (
	"context"
	"errors"
	"testing"
)

func TestFollowKeepsADocumentAndHowItsReadsWent(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	f, err := s.CreateFollow(ctx, IntakeFollow{Path: "/src/product/lookup.md", Name: "lookup", Epic: "DEV-1", Format: "markdown",
		Repo: "/src/app", By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if f.ID == 0 || f.CreatedAt.IsZero() || !f.ReadAt.IsZero() || !f.CheckedAt.IsZero() {
		t.Errorf("created %+v; want an id, a time, and no read yet", f)
	}
	if _, err := s.CreateFollow(ctx, IntakeFollow{Path: "/elsewhere/lookup.md", Name: "lookup", Epic: "DEV-2", Format: "markdown"}); !errors.Is(err, ErrExists) {
		t.Errorf("following lookup twice: %v; want ErrExists", err)
	}

	if err := s.RecordFollowRead(ctx, f.ID, FollowRead{Unversioned: "1.9"}); err != nil {
		t.Fatal(err)
	}
	got := onlyFollow(t, s)
	if got.ReadAt.IsZero() || !got.CheckedAt.Equal(got.ReadAt) || got.Error != "" || got.Unversioned != "1.9" {
		t.Errorf("after a read %+v; want it read now, no error, changed without a new version", got)
	}
	read := got.ReadAt

	if err := s.RecordFollowRead(ctx, f.ID, FollowRead{Error: "git fetch: no route to host"}); err != nil {
		t.Fatal(err)
	}
	got = onlyFollow(t, s)
	if !got.ReadAt.Equal(read) || got.Error != "git fetch: no route to host" || got.Unversioned != "1.9" {
		t.Errorf("after a failed read %+v; want the last good read kept and the error", got)
	}
	if err := s.RecordFollowRead(ctx, f.ID, FollowRead{}); err != nil {
		t.Fatal(err)
	}
	if got = onlyFollow(t, s); got.Error != "" || got.Unversioned != "" {
		t.Errorf("after a clean read %+v; want no error and nothing unversioned", got)
	}
	if err := s.RecordFollowRead(ctx, 99, FollowRead{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown follow: %v; want ErrNotFound", err)
	}
}

// A follow of an epic whose tickets exist already says so when read back.
func TestFollowKeepsWhetherTheEpicsTicketsExist(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	if _, err := s.CreateFollow(ctx, IntakeFollow{Path: "/src/product/lookup.md", Name: "lookup", Epic: "DEV-1", Format: "markdown"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateFollow(ctx, IntakeFollow{Path: "/src/product/cart.md", Name: "cart", Epic: "DEV-3", Format: "markdown",
		Existing: true}); err != nil {
		t.Fatal(err)
	}
	if e, err := s.FollowByEpic(ctx, "DEV-3"); err != nil || !e.Existing {
		t.Errorf("follow of existing tickets = %+v, %v; want it kept as existing", e, err)
	}
	if e, _ := s.FollowByEpic(ctx, "DEV-1"); e.Existing {
		t.Error("a plain follow reads back as existing")
	}
}

func onlyFollow(t *testing.T, s *Store) IntakeFollow {
	t.Helper()
	fs, err := s.ListFollows(context.Background())
	if err != nil || len(fs) != 1 {
		t.Fatalf("ListFollows = %+v, %v; want one", fs, err)
	}
	return fs[0]
}

func TestFollowNewsAndLatestIntake(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	if _, err := s.LatestIntake(ctx, "lookup"); !errors.Is(err, ErrNotFound) {
		t.Errorf("LatestIntake before any: %v; want ErrNotFound", err)
	}
	f, err := s.CreateFollow(ctx, IntakeFollow{Path: "/p/lookup.md", Name: "lookup", Epic: "DEV-1", Format: "markdown"})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"1.9", "1.10"} {
		if _, err := s.CreateIntake(ctx, IntakeDoc{Name: "lookup", Version: v, Epic: "DEV-1", Format: "markdown"}, nil); err != nil {
			t.Fatal(err)
		}
	}
	latest, err := s.LatestIntake(ctx, "lookup")
	if err != nil || latest.Version != "1.10" {
		t.Errorf("LatestIntake = %+v, %v; want v1.10, the one taken in last", latest, err)
	}
	if err := s.AddFollowNews(ctx, f.ID, latest.ID); err != nil {
		t.Fatal(err)
	}
	news, err := s.FollowNews(ctx)
	if err != nil || len(news) != 1 || news[0].FollowID != f.ID || news[0].IntakeID != latest.ID || news[0].CreatedAt.IsZero() {
		t.Errorf("FollowNews = %+v, %v; want the one item", news, err)
	}
	if err := s.AddFollowNews(ctx, 99, latest.ID); err == nil {
		t.Error("news of an unknown follow was kept")
	}
}
