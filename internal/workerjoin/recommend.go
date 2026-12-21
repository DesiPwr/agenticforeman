package workerjoin

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// AllServers in a machine's servers means every server of the conductor.
const AllServers = "*"

// What a builder slot needs, for the recommendation: memory for its agent
// and checks, CPUs, and Docker memory for its ticket's stack. The machine's
// owner keeps ReserveMemoryMB for their own work.
const (
	SlotMemoryMB    = 4096
	ReserveMemoryMB = 4096
	CPUsPerSlot     = 2
	StackMemoryMB   = 2048
	// PlanNearlySpent is the plan usage from which a machine is offered one
	// slot at most, as its plan may stop it soon.
	PlanNearlySpent = 0.8
)

// Facts are what a machine's checks found, the figures the conductor
// recommends from. PlanUsage is the week's fraction used, -1 when unknown.
// RoundTripMS and Loss are the link to the conductor.
type Facts struct {
	MemoryMB       int      `json:"memory_mb"`
	CPUs           int      `json:"cpus"`
	DockerUp       bool     `json:"docker_up"`
	DockerMemoryMB int      `json:"docker_memory_mb"`
	DiskFreeMB     int      `json:"disk_free_mb"`
	ClaudeLoggedIn bool     `json:"claude_logged_in"`
	PlanUsage      float64  `json:"plan_usage"`
	GitHubLogin    string   `json:"github_login"`
	PushRepos      []string `json:"push_repos"`
	Connectors     []string `json:"connectors"`
	AFMVersion     string   `json:"afm_version"`
	RoundTripMS    int      `json:"round_trip_ms"`
	Loss           float64  `json:"loss"`
}

// Offer is what a machine offers, or what is approved of it.
type Offer struct {
	Servers []string `json:"servers"`
	Slots   int      `json:"slots"`
	Repos   []string `json:"repos"`
}

// Conductor is what the conductor has to offer work from: its servers and
// the repos of its projects.
type Conductor struct {
	Servers []string `json:"servers"`
	Repos   []string `json:"repos"`
}

// Recommendation is what afm proposes to approve of a machine, the reason
// for each part, and what it left out and why.
type Recommendation struct {
	Servers []string  `json:"servers"`
	Slots   int       `json:"slots"`
	Repos   []string  `json:"repos"`
	Reasons []Reason  `json:"reasons"`
	LeftOut []LeftOut `json:"left_out"`
}

// Reason is why the recommendation proposes what it does of What: slots,
// repos or servers.
type Reason struct {
	What string `json:"what"`
	Why  string `json:"why"`
}

// LeftOut is one server or repo the machine offered, or could have, that
// the recommendation leaves out. Kind is server or repo.
type LeftOut struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	Why  string `json:"why"`
}

// Recommend proposes what to approve of a machine from its checks' facts,
// its offer and what the conductor has.
func Recommend(f Facts, o Offer, c Conductor) Recommendation {
	r := Recommendation{Servers: []string{}, Repos: []string{}, Reasons: []Reason{}, LeftOut: []LeftOut{}}
	slots, why := SlotsFor(f, o.Slots)
	r.Slots = slots
	r.Reasons = append(r.Reasons, Reason{What: "slots", Why: why})
	r.recommendRepos(f, o, c)
	r.recommendServers(o, c)
	return r
}

// SlotsFor is how many builder slots the machine's figures allow, at most
// offered when offered is above zero, and why, naming the figure that
// limits it.
func SlotsFor(f Facts, offered int) (int, string) {
	if !f.DockerUp {
		return 0, "no slots: Docker is not running, and every ticket's checks need it"
	}
	limits := []struct {
		n   int
		why string
	}{
		{max(0, (f.MemoryMB-ReserveMemoryMB)/SlotMemoryMB), fmt.Sprintf("%d MB of memory, less %d MB kept for its owner, allows %%d at %d MB each", f.MemoryMB, ReserveMemoryMB, SlotMemoryMB)},
		{max(0, f.CPUs/CPUsPerSlot), fmt.Sprintf("%d CPUs allow %%d at %d each", f.CPUs, CPUsPerSlot)},
		{max(0, f.DockerMemoryMB/StackMemoryMB), fmt.Sprintf("Docker's %d MB allows %%d stacks at %d MB each", f.DockerMemoryMB, StackMemoryMB)},
	}
	if offered > 0 {
		limits = append(limits, struct {
			n   int
			why string
		}{offered, "its owner offered %d"})
	}
	low := slices.MinFunc(limits, func(a, b struct {
		n   int
		why string
	}) int {
		return a.n - b.n
	})
	n := low.n
	parts := make([]string, 0, len(limits))
	for _, l := range limits {
		parts = append(parts, fmt.Sprintf(l.why, l.n))
	}
	why := fmt.Sprintf("%s: %s", plural(n, "slot"), strings.Join(parts, "; "))
	if f.PlanUsage >= PlanNearlySpent && n > 1 {
		n = 1
		why = fmt.Sprintf("1 slot: its Claude plan is %.0f%% used this week and may stop it soon; %s", f.PlanUsage*100, strings.Join(parts, "; "))
	}
	return n, why
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func (r *Recommendation) recommendRepos(f Facts, o Offer, c Conductor) {
	seen := map[string]bool{}
	for _, repo := range append(slices.Clone(o.Repos), c.Repos...) {
		if seen[repo] {
			continue
		}
		seen[repo] = true
		switch {
		case !slices.Contains(c.Repos, repo):
			r.LeftOut = append(r.LeftOut, LeftOut{Kind: "repo", Name: repo, Why: "not a project on this conductor"})
		case !slices.Contains(f.PushRepos, repo):
			r.LeftOut = append(r.LeftOut, LeftOut{Kind: "repo", Name: repo, Why: "its GitHub login " + loginOf(f) + " cannot push to it"})
		case !slices.Contains(o.Repos, repo):
			r.LeftOut = append(r.LeftOut, LeftOut{Kind: "repo", Name: repo, Why: "its owner did not offer it"})
		default:
			r.Repos = append(r.Repos, repo)
		}
	}
	why := fmt.Sprintf("%d of the conductor's %d project repos: those its owner offered that %s can push to", len(r.Repos), len(c.Repos), loginOf(f))
	r.Reasons = append(r.Reasons, Reason{What: "repos", Why: why})
}

func loginOf(f Facts) string {
	if f.GitHubLogin == "" {
		return "(none)"
	}
	return f.GitHubLogin
}

func (r *Recommendation) recommendServers(o Offer, c Conductor) {
	offered := o.Servers
	if slices.Contains(offered, AllServers) {
		offered = c.Servers
	}
	for _, s := range offered {
		switch {
		case !slices.Contains(c.Servers, s):
			r.LeftOut = append(r.LeftOut, LeftOut{Kind: "server", Name: s, Why: "not a server on this conductor"})
		case len(r.Repos) == 0:
			r.LeftOut = append(r.LeftOut, LeftOut{Kind: "server", Name: s, Why: "no repo of it this machine can build"})
		default:
			r.Servers = append(r.Servers, s)
		}
	}
	why := fmt.Sprintf("%d of the %d servers it offered: those on this conductor with a repo it can build", len(r.Servers), len(o.Servers))
	r.Reasons = append(r.Reasons, Reason{What: "servers", Why: why})
}

// ErrWidens is an approval or change giving a machine more than it offered.
var ErrWidens = errors.New("more than the machine offered")

// Narrows checks that chosen asks no more of a machine than offer: no
// more slots, and only repos and servers it offered.
func Narrows(offer, chosen Offer) error {
	if chosen.Slots < 0 {
		return fmt.Errorf("%d slots: %w", chosen.Slots, ErrWidens)
	}
	if chosen.Slots > offer.Slots {
		return fmt.Errorf("%d slots where it offered %d: %w", chosen.Slots, offer.Slots, ErrWidens)
	}
	for _, r := range chosen.Repos {
		if !slices.Contains(offer.Repos, r) {
			return fmt.Errorf("repo %s, which it did not offer: %w", r, ErrWidens)
		}
	}
	if slices.Contains(offer.Servers, AllServers) {
		return nil
	}
	for _, s := range chosen.Servers {
		if !slices.Contains(offer.Servers, s) {
			return fmt.Errorf("server %s, which it did not offer: %w", s, ErrWidens)
		}
	}
	return nil
}
