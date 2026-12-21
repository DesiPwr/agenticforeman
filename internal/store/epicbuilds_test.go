package store

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// An epic built from each repo's own project keeps which project each repo
// takes, in order, and reads them back.
func TestEpicBuildKeepsEachReposProject(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	repos := []EpicBuildRepo{{Repo: "core-services", Project: "ss"}, {Repo: "globex-web", Project: "web"}}
	if err := s.SetEpicBuild(ctx, EpicBuild{Epic: "DEV-12", Repos: repos, Builders: 6, UsageMax: 0.93, WeeklyCap: 0.95}); err != nil {
		t.Fatal(err)
	}
	got, err := s.EpicBuild(ctx, "DEV-12")
	if err != nil {
		t.Fatal(err)
	}
	if got.Project != "" || !slices.Equal(got.Repos, repos) {
		t.Errorf("EpicBuild = %+v, want no one project and repos %+v", got, repos)
	}
}

// An epic's build options are kept once and read back; a later save
// replaces them, and an epic with none wraps ErrNotFound.
func TestEpicBuildOptionsAreKept(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	if _, err := s.EpicBuild(ctx, "DEV-10"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("EpicBuild before any save = %v, want ErrNotFound", err)
	}
	want := EpicBuild{Epic: "DEV-10", Project: "billing", Builders: 6, UsageMax: 0.93, WeeklyCap: 0.95, By: "naresh"}
	if err := s.SetEpicBuild(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := s.EpicBuild(ctx, "DEV-10")
	if err != nil {
		t.Fatal(err)
	}
	if got.Project != want.Project || got.Builders != 6 || got.UsageMax != 0.93 || got.WeeklyCap != 0.95 || got.By != "naresh" || got.SetAt.IsZero() {
		t.Errorf("EpicBuild = %+v, want %+v with when it was set", got, want)
	}
	want.Builders = 3
	if err := s.SetEpicBuild(ctx, want); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.EpicBuild(ctx, "DEV-10"); got.Builders != 3 {
		t.Errorf("after a second save builders = %d, want 3", got.Builders)
	}
}

// An epic's runs are its own, newest first.
func TestEpicRuns(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	var mine []int64
	for _, epic := range []string{"DEV-10", "DEV-11", "DEV-10"} {
		r, err := s.CreateRun(ctx, Run{Epic: epic, StartedBy: "n", State: RunPlanned, Repo: "o/r"})
		if err != nil {
			t.Fatal(err)
		}
		if epic == "DEV-10" {
			mine = append([]int64{r.ID}, mine...)
		}
	}
	rs, err := s.EpicRuns(ctx, "DEV-10")
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 2 || rs[0].ID != mine[0] || rs[1].ID != mine[1] {
		t.Errorf("EpicRuns = %+v, want runs %v", rs, mine)
	}
}
