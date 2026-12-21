package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// EpicBuild is how an epic's builds run: the kept project whose repos and
// options they use, or, when no one project holds every repo, the kept
// project each repo takes its options from; and the builders and usage
// limits set over the projects', kept the first time a person starts
// building the epic.
type EpicBuild struct {
	Epic      string
	Project   string
	Repos     []EpicBuildRepo
	Builders  int
	UsageMax  float64
	WeeklyCap float64
	By        string
	SetAt     time.Time
}

// EpicBuildRepo is one repo of an epic, as its drafts name it, and the kept
// project whose options it takes.
type EpicBuildRepo struct {
	Repo    string `json:"repo"`
	Project string `json:"project"`
}

// SetEpicBuild keeps an epic's build options, replacing any kept before.
func (s *Store) SetEpicBuild(ctx context.Context, b EpicBuild) error {
	repos := ""
	if len(b.Repos) > 0 {
		raw, err := json.Marshal(b.Repos)
		if err != nil {
			return fmt.Errorf("keep build options of epic %s: %w", b.Epic, err)
		}
		repos = string(raw)
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO epic_builds (epic, project, repos, builders, usage_max, weekly_cap, set_by, set_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT (epic) DO UPDATE SET project = excluded.project, repos = excluded.repos, builders = excluded.builders,
		   usage_max = excluded.usage_max, weekly_cap = excluded.weekly_cap, set_by = excluded.set_by, set_at = excluded.set_at`,
		b.Epic, b.Project, repos, b.Builders, b.UsageMax, b.WeeklyCap, b.By, s.stamp())
	if err != nil {
		return fmt.Errorf("keep build options of epic %s: %w", b.Epic, err)
	}
	return nil
}

// EpicRuns returns every run of an epic, newest first.
func (s *Store) EpicRuns(ctx context.Context, epic string) ([]Run, error) {
	ids, err := queryAll(ctx, s.db, "list runs of "+epic, scanID, `SELECT id FROM runs WHERE epic = ? ORDER BY id DESC`, epic)
	if err != nil {
		return nil, err
	}
	return s.getRuns(ctx, ids)
}

// EpicBuild is an epic's kept build options, or an error wrapping
// ErrNotFound when none were kept.
func (s *Store) EpicBuild(ctx context.Context, epic string) (EpicBuild, error) {
	var b EpicBuild
	var repos, at string
	err := s.db.QueryRowContext(ctx,
		`SELECT epic, project, repos, builders, usage_max, weekly_cap, set_by, set_at FROM epic_builds WHERE epic = ?`, epic).
		Scan(&b.Epic, &b.Project, &repos, &b.Builders, &b.UsageMax, &b.WeeklyCap, &b.By, &at)
	if err != nil {
		return EpicBuild{}, notFound(err, fmt.Sprintf("get build options of epic %s", epic))
	}
	if repos != "" {
		if err := json.Unmarshal([]byte(repos), &b.Repos); err != nil {
			return EpicBuild{}, fmt.Errorf("read build options of epic %s: %w", epic, err)
		}
	}
	if b.SetAt, err = parseTime(at); err != nil {
		return EpicBuild{}, err
	}
	return b, nil
}
