package scheduler

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// DefaultUsageLimit is the plan usage at which a machine takes no new
// ticket or turn when the server's setting gives none.
const DefaultUsageLimit = 0.8

// ErrNoMachine is a ticket no machine can take now.
var ErrNoMachine = errors.New("no machine can take the ticket")

// Candidate is one machine a ticket could build on, as placement weighs
// it. FreeSlots are the lower of its approved and affordable
// slots less those busy; Held is why its usual capacity checks fail, ""
// when they pass. HoursEnd is when its owner's hours end, zero for none.
// Done, Failed and AvgMinutes are its past tickets of the ticket's repo.
type Candidate struct {
	Machine      string
	FreeSlots    int
	Busy         int
	Held         string
	Warm         bool
	ImagesBuilt  bool
	FreeMemoryMB int
	DockerRoomMB int
	CPUIdle      float64
	Connectors   []string
	HoursEnd     time.Time
	Usage        float64
	RoundTripMS  int
	Done         int
	Failed       int
	AvgMinutes   float64
}

// Need is what a ticket asks of a machine: its repo, the connectors its
// review needs, and how long it is expected to take. UsageLimit is the
// server's plan usage limit as it reads now: a machine at or over
// it takes no new ticket; zero is DefaultUsageLimit.
type Need struct {
	Repo       string
	Connectors []string
	Expected   time.Duration
	UsageLimit float64
}

// usageLimit is the plan usage limit n is placed under.
func (n Need) usageLimit() float64 {
	return cmp.Or(n.UsageLimit, DefaultUsageLimit)
}

// Ranked is a candidate with its score, and why it was ruled out, "" when
// it may build.
type Ranked struct {
	Candidate
	Score float64
	Out   string
}

// Machines are the candidates for a ticket and what it needs.
type Machines interface {
	Candidates(ctx context.Context, t tracker.Ticket) (Need, []Candidate, error)
}

// Scored places each ticket on the best of its candidates.
type Scored struct {
	Machines Machines
	Now      func() time.Time
}

// Place scores t's candidates and chooses the best.
func (s Scored) Place(ctx context.Context, t tracker.Ticket) (Place, error) {
	return s.place(ctx, t, nil)
}

// PlaceIn is Place with the candidates capped by the run's room.
func (s Scored) PlaceIn(ctx context.Context, t tracker.Ticket, room Room) (Place, error) {
	return s.place(ctx, t, &room)
}

func (s Scored) place(ctx context.Context, t tracker.Ticket, room *Room) (Place, error) {
	need, cands, err := s.Machines.Candidates(ctx, t)
	if err != nil {
		return Place{}, fmt.Errorf("place %s: %w", t.Key, err)
	}
	if room != nil {
		cands = withRoom(cands, *room)
	}
	p, _, err := Score(s.now(), need, cands)
	if err != nil {
		return Place{}, fmt.Errorf("place %s: %w", t.Key, err)
	}
	return p, nil
}

// now is the scorer's clock.
func (s Scored) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Score rules out the candidates that cannot take the ticket now and ranks
// the rest, best first: a warm repo and built images, free memory and
// Docker room, CPU idle, link quality and past speed count for a machine;
// each past failure of the repo and, more than any figure, each ticket it
// is building now count against it, so tickets spread over every eligible
// machine. Ties go to the conductor, then by name. The Place says why in
// plain words, naming the runner-up.
func Score(now time.Time, need Need, cands []Candidate) (Place, []Ranked, error) {
	ranked := make([]Ranked, 0, len(cands))
	for _, c := range cands {
		ranked = append(ranked, Ranked{Candidate: c, Out: ruledOut(now, need, c), Score: score(need, c)})
	}
	slices.SortStableFunc(ranked, func(a, b Ranked) int {
		if (a.Out == "") != (b.Out == "") {
			return boolOrder(a.Out != "", b.Out != "")
		}
		return cmp.Or(cmp.Compare(b.Score, a.Score), boolOrder(a.Machine != Conductor, b.Machine != Conductor),
			cmp.Compare(a.Machine, b.Machine))
	})
	if uw := usageWait(need, cands); uw != nil {
		return Place{}, ranked, uw
	}
	if len(ranked) == 0 || ranked[0].Out != "" {
		return Place{}, ranked, fmt.Errorf("%w: %s", ErrNoMachine, outText(ranked))
	}
	best := ranked[0]
	why := fmt.Sprintf("%s builds it: %s", best.Machine, strings.Join(merits(need, best.Candidate), ", "))
	if behind := behindText(need, best, ranked[1:]); behind != "" {
		why += "; " + behind
	}
	return Place{Machine: best.Machine, Why: why}, ranked, nil
}

func boolOrder(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	}
	return -1
}

// expected is how long the ticket should take on c: its own past speed for
// the repo when known, else the ticket's estimate.
func expected(need Need, c Candidate) time.Duration {
	if c.AvgMinutes > 0 {
		return time.Duration(c.AvgMinutes * float64(time.Minute))
	}
	return need.Expected
}

func ruledOut(now time.Time, need Need, c Candidate) string {
	// Plan usage comes first: a worker over it affords no slot, and saying
	// "no free slot" would hide why.
	switch {
	case c.Usage >= need.usageLimit():
		return fmt.Sprintf("its plan usage %.0f%% is at or over %.0f%%", c.Usage*100, need.usageLimit()*100)
	case c.FreeSlots <= 0:
		return "it has no free slot"
	case c.Held != "":
		return c.Held
	}
	for _, conn := range need.Connectors {
		if !slices.Contains(c.Connectors, conn) {
			return fmt.Sprintf("it lacks the %s connector the review needs", conn)
		}
	}
	if !c.HoursEnd.IsZero() {
		left, takes := c.HoursEnd.Sub(now), expected(need, c)
		if left < takes {
			return fmt.Sprintf("its hours end in %s, before the %s the ticket is expected to take", minutes(left), minutes(takes))
		}
	}
	return ""
}

func minutes(d time.Duration) string {
	m := int(math.Round(max(d, 0).Minutes()))
	if m == 1 {
		return "1 minute"
	}
	return fmt.Sprintf("%d minutes", m)
}

// score weighs c: each part is worth up to a few points, so no one figure
// outweighs a warm repo.
func score(need Need, c Candidate) float64 {
	s := 0.0
	if c.Warm {
		s += 3
	}
	if c.ImagesBuilt {
		s += 2
	}
	s += math.Min(float64(c.FreeMemoryMB)/4096, 2)
	s += math.Min(float64(c.DockerRoomMB)/4096, 2)
	if c.CPUIdle > 0 {
		s += math.Min(c.CPUIdle/50, 2)
	}
	s -= math.Min(float64(c.RoundTripMS)/100, 2)
	if c.AvgMinutes > 0 && need.Expected > 0 {
		s += math.Max(math.Min(need.Expected.Minutes()/c.AvgMinutes-1, 1), -1)
	}
	return s - float64(c.Failed) - float64(busyWeight*max(c.Busy, 0))
}

// merits are what c has going for it, in words.
func merits(need Need, c Candidate) []string {
	var out []string
	switch {
	case c.Warm && c.ImagesBuilt:
		out = append(out, "its repo is already cloned and its images built")
	case c.Warm:
		out = append(out, "its repo is already cloned")
	}
	if c.FreeSlots == 1 {
		out = append(out, "1 free slot")
	} else {
		out = append(out, fmt.Sprintf("%d free slots", c.FreeSlots))
	}
	// A figure that was not read is 0 and left unsaid, never stated as
	// nothing free.
	if c.FreeMemoryMB > 0 {
		out = append(out, fmt.Sprintf("%.1f GB free memory", float64(c.FreeMemoryMB)/1024))
	}
	if c.DockerRoomMB > 0 {
		out = append(out, fmt.Sprintf("%.1f GB Docker room", float64(c.DockerRoomMB)/1024))
	}
	if c.CPUIdle >= 0 {
		out = append(out, fmt.Sprintf("CPU %.0f%% idle", c.CPUIdle))
	}
	out = append(out, fmt.Sprintf("plan usage %.0f%%", c.Usage*100))
	if c.Machine != Conductor {
		out = append(out, fmt.Sprintf("a %d ms link", c.RoundTripMS))
	}
	if c.Done > 0 && c.AvgMinutes > 0 {
		out = append(out, fmt.Sprintf("it built %s %s in %.0f minutes on average", need.Repo, times(c.Done), c.AvgMinutes))
	}
	if c.Failed > 0 {
		out = append(out, fmt.Sprintf("though it failed %s %s", need.Repo, times(c.Failed)))
	}
	return out
}

func times(n int) string {
	switch n {
	case 1:
		return "once"
	case 2:
		return "twice"
	}
	return fmt.Sprintf("%d times", n)
}

// busyWeight is what each slot a machine has busy costs its score: more
// than every figure together can add, so tickets spread one to each
// eligible machine before any takes a second, and among machines equally
// loaded the best figures win.
const busyWeight = 16

// shownOut is how many ruled-out machines a reason names before it counts
// the rest, so it stays one readable line with many workers.
const shownOut = 3

// behindText names the runner-up, its score against the winner's and what
// counted against it, counts the others that ranked lower, and says why
// the first few ruled out were.
func behindText(need Need, best Ranked, rest []Ranked) string {
	var head, outs []string
	lower, out := 0, 0
	for _, r := range rest {
		switch {
		case r.Out != "":
			out++
			if out <= shownOut {
				outs = append(outs, fmt.Sprintf("%s was ruled out: %s", r.Machine, r.Out))
			}
		case lower == 0:
			lower++
			head = append(head, runnerUp(need, best, r))
		default:
			lower++
		}
	}
	if lower > 1 {
		head = append(head, fmt.Sprintf("%d more ranked lower", lower-1))
	}
	if out > shownOut {
		outs = append(outs, fmt.Sprintf("%d more were ruled out", out-shownOut))
	}
	return strings.Join(append(head, outs...), "; ")
}

// runnerUp says which machine came second, by how much, and what counted
// against it.
func runnerUp(need Need, best, r Ranked) string {
	s := fmt.Sprintf("the runner-up was %s, scoring %.1f against %.1f", r.Machine, r.Score, best.Score)
	var against []string
	switch {
	case r.Busy == 1:
		against = append(against, "1 ticket building")
	case r.Busy > 1:
		against = append(against, fmt.Sprintf("%d tickets building", r.Busy))
	}
	if r.Failed > 0 {
		against = append(against, fmt.Sprintf("it failed %s %s", need.Repo, times(r.Failed)))
	}
	if len(against) > 0 {
		s += " (" + strings.Join(against, ", ") + ")"
	}
	return s
}

func outText(ranked []Ranked) string {
	if len(ranked) == 0 {
		return "no machine is online"
	}
	parts := make([]string, 0, len(ranked))
	for _, r := range ranked {
		parts = append(parts, fmt.Sprintf("%s: %s", r.Machine, r.Out))
	}
	return strings.Join(parts, "; ")
}
