package e2eseed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The daily-path scenarios: each leaves one small fixture in a
// throwaway server's store, for one e2e flow to drive a path the
// every-kind seed only renders, with what GitHub says set by the flow.
var scenarios = map[string]func(seeder, context.Context) error{
	"ready":        seeder.ready,
	"blocked":      seeder.blocked,
	"question":     seeder.question,
	"disk-healthy": seeder.diskHealthy,
	"disk-low":     seeder.diskLow,
	"worker":       seeder.worker,
}

// diskEpic is the run the disk scenarios sample in.
const diskEpic = "Disk"

// SeedScenario opens the store at path and leaves the named scenario in
// it. repo is the GitHub repo of the server's kept project.
func SeedScenario(ctx context.Context, path, repo, name string) error {
	seed, ok := scenarios[name]
	if !ok {
		return fmt.Errorf("seed scenario: no scenario %q; there are %s", name, strings.Join(scenarioNames(), ", "))
	}
	if path == "" || repo == "" {
		return errors.New("seed scenario: a store and a repo are both needed")
	}
	st, err := store.Open(ctx, path)
	if err != nil {
		return fmt.Errorf("seed scenario: %w", err)
	}
	defer func() { _ = st.Close() }()
	if err := seed(seeder{st: st, repo: repo}, ctx); err != nil {
		return fmt.Errorf("seed scenario %s: %w", name, err)
	}
	return nil
}

func scenarioNames() []string {
	names := make([]string, 0, len(scenarios))
	for n := range scenarios {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// inReview is a running run of epic with tickets planned in order, each
// with its pull request open in review, its number the key's.
func (s seeder) inReview(ctx context.Context, epic string, tickets ...plan.Ticket) error {
	r, err := s.st.CreateRun(ctx, store.Run{Epic: epic, StartedBy: "e2e", State: store.RunRunning, Repo: s.repo})
	if err != nil {
		return fmt.Errorf("create the %s run: %w", epic, err)
	}
	if err := s.approvedPlan(ctx, r.ID, tickets...); err != nil {
		return err
	}
	for _, tk := range tickets {
		var n int
		if _, err := fmt.Sscanf(tk.Key, "DEV-%d", &n); err != nil {
			return fmt.Errorf("number %s's pull request: %w", tk.Key, err)
		}
		t := store.Ticket{RunID: r.ID, Key: tk.Key, Repo: s.repo, State: scheduler.StateReview, Branch: "afm/" + strings.ToLower(tk.Key), PR: n}
		if err := s.st.SaveTicket(ctx, t); err != nil {
			return fmt.Errorf("save %s: %w", tk.Key, err)
		}
	}
	return nil
}

// ready is DEV-2's pull request #2 in review: a Merge item while GitHub
// says it is green and approved, refused once GitHub says otherwise.
func (s seeder) ready(ctx context.Context) error {
	return s.inReview(ctx, "Ready", plan.Ticket{Key: "DEV-2"})
}

// blocked is DEV-1's pull request #1, which by its plan merges only after
// DEV-2's #2.
func (s seeder) blocked(ctx context.Context) error {
	return s.inReview(ctx, "Blocked", plan.Ticket{Key: "DEV-2"}, plan.Ticket{Key: "DEV-1", DependsOn: []string{"DEV-2"}})
}

// question is DEV-1's builder at work, which asked the operator a
// question: a reply reaches it, so the question leaves the feed.
func (s seeder) question(ctx context.Context) error {
	r, err := s.st.CreateRun(ctx, store.Run{Epic: "Asking", StartedBy: "e2e", State: store.RunRunning, Repo: s.repo})
	if err != nil {
		return fmt.Errorf("create the asking run: %w", err)
	}
	if err := s.approvedPlan(ctx, r.ID, plan.Ticket{Key: "DEV-1"}); err != nil {
		return err
	}
	if err := s.st.SaveTicket(ctx, store.Ticket{RunID: r.ID, Key: "DEV-1", Repo: s.repo, State: scheduler.StateBuilding, Branch: "afm/dev-1"}); err != nil {
		return fmt.Errorf("save DEV-1: %w", err)
	}
	m := store.Message{RunID: r.ID, From: "builder-DEV-1", To: "operator", Kind: store.KindQuestion, Body: "should the list be sorted by name?"}
	if _, err := s.st.SendMessage(ctx, m); err != nil {
		return fmt.Errorf("send DEV-1's question: %w", err)
	}
	return nil
}

// diskHealthy is a running run whose last sample has plenty of disk space.
func (s seeder) diskHealthy(ctx context.Context) error {
	r, err := s.st.CreateRun(ctx, store.Run{Epic: diskEpic, StartedBy: "e2e", State: store.RunRunning, Repo: s.repo})
	if err != nil {
		return fmt.Errorf("create the disk run: %w", err)
	}
	return s.sample(ctx, r.ID, disk.Space{HostFree: 400 * disk.GB, DockerFree: 300 * disk.GB, Docker: true})
}

// diskLow samples little disk space in the run diskHealthy left.
func (s seeder) diskLow(ctx context.Context) error {
	runs, err := s.st.AllRuns(ctx)
	if err != nil {
		return fmt.Errorf("list the runs: %w", err)
	}
	i := slices.IndexFunc(runs, func(r store.Run) bool { return r.Epic == diskEpic })
	if i < 0 {
		return errors.New("no disk run to sample in: seed disk-healthy first")
	}
	return s.sample(ctx, runs[i].ID, disk.Space{HostFree: 3 * disk.GB, DockerFree: 2 * disk.GB, Docker: true})
}

func (s seeder) sample(ctx context.Context, run int64, space disk.Space) error {
	body, err := json.Marshal(resources.Sample{RunID: run, Machine: resources.Machine{Disk: &space}})
	if err != nil {
		return fmt.Errorf("write the disk sample: %w", err)
	}
	if _, err := s.st.AppendEvent(ctx, store.Event{RunID: run, Kind: resources.EventSampled, Subject: "run", Body: string(body)}); err != nil {
		return fmt.Errorf("record the disk sample: %w", err)
	}
	return nil
}
