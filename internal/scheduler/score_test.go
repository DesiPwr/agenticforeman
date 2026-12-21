package scheduler

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

var scoreNow = time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC)

// roomy is a worker with a free slot and equal room, the base each case
// changes.
func roomy(name string) Candidate {
	return Candidate{Machine: name, FreeSlots: 2, FreeMemoryMB: 8192, DockerRoomMB: 4096, CPUIdle: 60, Usage: 0.2, RoundTripMS: 20}
}

func TestScore(t *testing.T) {
	t.Parallel()
	review := Need{Repo: "acme/web", Connectors: []string{"linear"}, Expected: 45 * time.Minute}
	plain := Need{Repo: "acme/web", Expected: 45 * time.Minute}
	with := func(c Candidate, f func(*Candidate)) Candidate { f(&c); return c }
	for _, tt := range []scoreCase{
		{name: "a warm repo beats a cold one with equal room", need: plain,
			cands: []Candidate{roomy("cold"), with(roomy("warm"), func(c *Candidate) { c.Warm, c.ImagesBuilt = true, true })},
			want:  "warm", says: []string{"already cloned", "images built"}},
		{name: "a missing connector rules a machine out for review", need: review,
			cands: []Candidate{with(roomy("a"), func(c *Candidate) { c.Warm = true }), with(roomy("b"), func(c *Candidate) { c.Connectors = []string{"linear"} })},
			want:  "b", out: "a", says: []string{"lacks the linear connector"}},
		{name: "plan usage at 80% rules it out", need: plain,
			cands: []Candidate{with(roomy("busy"), func(c *Candidate) { c.Usage, c.Warm = 0.8, true }), roomy("free")},
			want:  "free", out: "busy", says: []string{"plan usage 80%"}},
		{name: "a 45-minute ticket is not started 10 minutes before the hours end", need: plain,
			cands: []Candidate{with(roomy("late"), func(c *Candidate) { c.HoursEnd, c.Warm = scoreNow.Add(10*time.Minute), true }), roomy("other")},
			want:  "other", out: "late", says: []string{"hours end in 10 minutes", "45 minutes"}},
		{name: "a machine that failed this repo twice ranks lower", need: plain,
			cands: []Candidate{with(roomy("flaky"), func(c *Candidate) { c.Failed = 2 }), roomy("steady")},
			want:  "steady", says: []string{"flaky", "failed acme/web twice"}},
		{name: "its own past speed decides whether it finishes", need: plain,
			cands: []Candidate{with(roomy("quick"), func(c *Candidate) { c.HoursEnd, c.AvgMinutes = scoreNow.Add(30*time.Minute), 20 })},
			want:  "quick"},
		{name: "no free slot rules it out", need: plain,
			cands: []Candidate{with(roomy("full"), func(c *Candidate) { c.FreeSlots, c.Warm = 0, true }), roomy("open")},
			want:  "open", out: "full", says: []string{"no free slot"}},
		{name: "plan usage is said over the no free slot it leaves", need: plain,
			cands: []Candidate{with(roomy("spent"), func(c *Candidate) { c.FreeSlots, c.Usage, c.Warm = 0, 0.85, true }), roomy("open")},
			want:  "open", out: "spent", says: []string{"plan usage 85%"}},
		{name: "a held machine is ruled out with its check's reason", need: plain,
			cands: []Candidate{with(roomy("low"), func(c *Candidate) { c.Held, c.Warm = "free memory would be 100 MiB", true }), roomy("ok")},
			want:  "ok", out: "low", says: []string{"free memory would be 100 MiB"}},
		{name: "a figure that was not read is not stated as zero", need: plain,
			cands: []Candidate{{Machine: Conductor, FreeSlots: 1, Warm: true, CPUIdle: -1}},
			want:  Conductor, says: []string{"already cloned"}, never: []string{"0.0 GB free memory", "CPU -1"}},
		{name: "ties go to the conductor", need: plain,
			cands: []Candidate{roomy("zed"), roomy(Conductor), roomy("abe")}, want: Conductor},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.check(t)
		})
	}
}

// scoreCase is one placement: the candidates, the machine that should win,
// what its reason should say, and a machine that should be ruled out.
type scoreCase struct {
	name  string
	need  Need
	cands []Candidate
	want  string
	says  []string
	never []string
	out   string
}

func (tt scoreCase) check(t *testing.T) {
	t.Helper()
	p, ranked, err := Score(scoreNow, tt.need, tt.cands)
	if err != nil {
		t.Fatal(err)
	}
	if p.Machine != tt.want {
		t.Fatalf("placed on %s; want %s (%s)", p.Machine, tt.want, p.Why)
	}
	for _, s := range tt.says {
		if !strings.Contains(p.Why, s) {
			t.Errorf("why %q does not say %q", p.Why, s)
		}
	}
	for _, s := range tt.never {
		if strings.Contains(p.Why, s) {
			t.Errorf("why %q says %q", p.Why, s)
		}
	}
	for _, r := range ranked {
		if tt.out != "" && r.Machine == tt.out && r.Out == "" {
			t.Errorf("%s was not ruled out", tt.out)
		}
	}
	if len(ranked) != len(tt.cands) {
		t.Errorf("%d ranked; want every candidate", len(ranked))
	}
}

func TestScoreWithNoMachineLeft(t *testing.T) {
	t.Parallel()
	c := roomy("full")
	c.FreeSlots = 0
	_, _, err := Score(scoreNow, Need{}, []Candidate{c})
	if !errors.Is(err, ErrNoMachine) || !strings.Contains(err.Error(), "no free slot") {
		t.Errorf("err = %v; want ErrNoMachine saying why", err)
	}
}

type fakeMachines struct {
	need  Need
	cands []Candidate
	err   error
}

func (f fakeMachines) Candidates(context.Context, tracker.Ticket) (Need, []Candidate, error) {
	return f.need, f.cands, f.err
}

func TestScoredPlaces(t *testing.T) {
	t.Parallel()
	warm := roomy("warm")
	warm.Warm = true
	s := Scored{Machines: fakeMachines{cands: []Candidate{roomy("cold"), warm}}, Now: func() time.Time { return scoreNow }}
	p, err := s.Place(context.Background(), tracker.Ticket{Key: "DEV-1"})
	if err != nil || p.Machine != "warm" {
		t.Errorf("Place = %+v, %v; want warm", p, err)
	}
	s.Machines = fakeMachines{err: errors.New("store gone")}
	if _, err := s.Place(context.Background(), tracker.Ticket{Key: "DEV-1"}); err == nil {
		t.Error("a failed read placed the ticket")
	}
}
