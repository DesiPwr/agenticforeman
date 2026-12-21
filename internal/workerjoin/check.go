package workerjoin

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// ErrNotReady is a machine missing something it needs to join: Report's
// Missing says what and how to fix each.
var ErrNotReady = errors.New("this machine cannot join yet")

// Prober reads this machine for its checks.
type Prober interface {
	ClaudeLogin(ctx context.Context) error
	PlanUsage(ctx context.Context) (float64, error)
	GitHubLogin(ctx context.Context) (string, error)
	CanPush(ctx context.Context, repo string) (bool, error)
	DockerMemoryMB(ctx context.Context) (int, error)
	MemoryMB(ctx context.Context) (int, error)
	CPUs() int
	DiskFreeMB(ctx context.Context) (int, error)
	Connectors(ctx context.Context) ([]string, error)
}

// Missing is one thing a machine needs before it can join, and how its
// owner fixes it.
type Missing struct {
	What string `json:"what"`
	Fix  string `json:"fix"`
}

// Report is what a machine's checks found: the facts, each check as the
// join request carries it, and what is missing.
type Report struct {
	Facts     Facts               `json:"facts"`
	Checks    []workerproto.Check `json:"checks"`
	Missing   []Missing           `json:"missing"`
	Conductor Hello               `json:"conductor"`
}

func (r *Report) add(name string, ok bool, detail string) {
	r.Checks = append(r.Checks, workerproto.Check{Name: name, OK: ok, Detail: detail})
}

func (r *Report) miss(what, fix string) { r.Missing = append(r.Missing, Missing{What: what, Fix: fix}) }

// AskOptions are what a machine asks with. A zero Offer's parts are filled
// from the checks: every server, the repos it can push to, the slots its
// figures allow.
type AskOptions struct {
	Name    string
	Version string
	Offer   Offer
	Hours   string
	// Key is the key the machine's API key is sealed to.
	Key MachineKey
	// LinkKey is the public half, base64, of the machine's key for the link
	// to the conductor: the request names it, and the link lets
	// it in once the machine is approved.
	LinkKey string
	// Pings is how many times the link is tried, for its speed and loss;
	// zero means five.
	Pings int
}

// minPings are how many answers the conductor must give for the link to
// count as working.
const defaultPings = 5

// Ask checks this machine and the link, and when nothing is missing sends
// the join request. With something missing it sends nothing and answers
// ErrNotReady, the report saying what is missing and how to fix it.
func Ask(ctx context.Context, link Link, p Prober, c ConductorAPI, o AskOptions) (Report, Asked, error) {
	rep := Check(ctx, link, p, c, o)
	if len(rep.Missing) > 0 {
		return rep, Asked{}, ErrNotReady
	}
	offer := fillOffer(o.Offer, rep)
	fp, err := PublicFingerprint(o.LinkKey)
	if err != nil {
		return rep, Asked{}, fmt.Errorf("this machine's link key: %w", err)
	}
	req := &workerproto.JoinRequest{
		Name: o.Name, Owner: rep.Facts.GitHubLogin, PublicKey: o.LinkKey, Fingerprint: fp,
		Servers: offer.Servers, Slots: offer.Slots, Repos: offer.Repos, Hours: o.Hours,
		AFMVersion: o.Version, Addresses: []string{}, Checks: rep.Checks,
	}
	sub, err := NewSubmission(link.Code, req, rep.Facts, o.Key.Public())
	if err != nil {
		return rep, Asked{}, err
	}
	asked, err := c.Submit(ctx, sub)
	if err != nil {
		return rep, Asked{}, fmt.Errorf("send the join request: %w", err)
	}
	return rep, asked, nil
}

func fillOffer(o Offer, rep Report) Offer {
	if len(o.Servers) == 0 {
		o.Servers = slices.Clone(rep.Conductor.Servers)
	}
	if len(o.Repos) == 0 {
		o.Repos = slices.Clone(rep.Facts.PushRepos)
	}
	if o.Slots == 0 {
		o.Slots, _ = SlotsFor(rep.Facts, 0)
	}
	return o
}

// Check reads the link and this machine, changing nothing.
func Check(ctx context.Context, link Link, p Prober, c ConductorAPI, o AskOptions) Report {
	rep := Report{Facts: Facts{PlanUsage: -1, AFMVersion: o.Version}, Checks: []workerproto.Check{}, Missing: []Missing{}}
	linked := rep.checkLink(ctx, link, c, o.Pings)
	rep.checkClaude(ctx, p)
	rep.checkGitHub(ctx, p, linked)
	rep.checkMachine(ctx, p)
	if linked && rep.Conductor.Version != "" && rep.Conductor.Version != o.Version {
		rep.add("afm version", true, fmt.Sprintf("afm %s here, %s on the conductor", o.Version, rep.Conductor.Version))
	} else {
		rep.add("afm version", true, "afm "+o.Version)
	}
	return rep
}

// checkLink says hello to the conductor pings times, each on a fresh
// nonce it must sign as the link's fingerprint, timing each answer.
func (r *Report) checkLink(ctx context.Context, link Link, c ConductorAPI, pings int) bool {
	if pings <= 0 {
		pings = defaultPings
	}
	var times []time.Duration
	var last error
	for range pings {
		nonce, err := NewSecret()
		if err != nil {
			last = err
			continue
		}
		start := time.Now()
		h, err := c.Hello(ctx, link.Code, nonce)
		if err == nil {
			err = VerifyConductor(link.Fingerprint, h.PublicKey, nonce, h.Signature)
		}
		if err != nil {
			last = err
			if refusedOrWrong(err) {
				break
			}
			continue
		}
		times = append(times, time.Since(start))
		r.Conductor = h
	}
	return r.linkResult(link, pings, times, last)
}

func refusedOrWrong(err error) bool {
	var refused *RefusedError
	return errors.Is(err, ErrWrongConductor) || errors.As(err, &refused)
}

func (r *Report) linkResult(link Link, pings int, times []time.Duration, last error) bool {
	var refused *RefusedError
	switch {
	case errors.Is(last, ErrWrongConductor):
		r.add("conductor", false, last.Error())
		r.miss("The conductor's fingerprint does not match the link: "+last.Error(),
			"Do not join this address. Ask the conductor's operator for a new link (afm worker link --new) and check it came from them.")
		return false
	case errors.As(last, &refused):
		r.add("conductor", false, refused.Message)
		r.miss("The conductor refused the link: "+refused.Message, "Ask the conductor's operator for a new one (afm worker link --new).")
		return false
	case len(times) == 0:
		r.add("conductor", false, fmt.Sprintf("no answer from %s: %v", strings.Join(link.Addresses, ", "), last))
		r.miss("The conductor does not answer at "+strings.Join(link.Addresses, ", "),
			"Check this machine reaches that address (VPN on, the conductor's afm serve running), then run afm worker join again.")
		return false
	}
	sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
	r.Facts.RoundTripMS = int(times[len(times)/2].Milliseconds())
	r.Facts.Loss = float64(pings-len(times)) / float64(pings)
	r.add("conductor", true, fmt.Sprintf("%s proved its fingerprint; round trip %d ms, %.0f%% lost", link.Fingerprint, r.Facts.RoundTripMS, r.Facts.Loss*100))
	return true
}

func (r *Report) checkClaude(ctx context.Context, p Prober) {
	if err := p.ClaudeLogin(ctx); err != nil {
		r.add("Claude login", false, err.Error())
		r.miss("No Claude login: "+err.Error(), "Install Claude Code, run claude and log in with /login, then run afm worker join again. afm never reads the login.")
		return
	}
	r.Facts.ClaudeLoggedIn = true
	r.add("Claude login", true, "logged in")
	u, err := p.PlanUsage(ctx)
	if err != nil {
		r.add("Claude plan usage", true, "unknown: "+err.Error())
		return
	}
	r.Facts.PlanUsage = u
	r.add("Claude plan usage", true, fmt.Sprintf("%.0f%% of the week used", u*100))
}

func (r *Report) checkGitHub(ctx context.Context, p Prober, linked bool) {
	login, err := p.GitHubLogin(ctx)
	if err != nil {
		r.add("GitHub login", false, err.Error())
		r.miss("No GitHub login: "+err.Error(), "Run gh auth login as the account that will push this machine's branches, then run afm worker join again.")
		return
	}
	r.Facts.GitHubLogin = login
	r.add("GitHub login", true, "logged in as "+login)
	if !linked {
		return
	}
	r.Facts.PushRepos = []string{}
	var cannot []string
	for _, repo := range r.Conductor.Repos {
		ok, err := p.CanPush(ctx, repo)
		if err != nil || !ok {
			cannot = append(cannot, repo)
			continue
		}
		r.Facts.PushRepos = append(r.Facts.PushRepos, repo)
	}
	r.add("GitHub push access", len(r.Facts.PushRepos) > 0,
		fmt.Sprintf("can push to %s; cannot push to %s", listOr(r.Facts.PushRepos), listOr(cannot)))
	if len(r.Facts.PushRepos) == 0 {
		r.miss(fmt.Sprintf("%s cannot push to any of the conductor's repos (%s)", login, listOr(r.Conductor.Repos)),
			"Ask the repos' owners to give "+login+" write access, or log gh in to an account that has it (gh auth switch or gh auth login).")
	}
}

func listOr(l []string) string {
	if len(l) == 0 {
		return "none"
	}
	return strings.Join(l, ", ")
}

func (r *Report) checkMachine(ctx context.Context, p Prober) {
	mem, err := p.DockerMemoryMB(ctx)
	if err != nil {
		r.add("Docker", false, err.Error())
		r.miss("Docker is not running: "+err.Error(), "Start Docker (Docker Desktop, or colima start), then run afm worker join again.")
	} else {
		r.Facts.DockerUp, r.Facts.DockerMemoryMB = true, mem
		r.add("Docker", true, fmt.Sprintf("running with %d MB", mem))
	}
	if r.Facts.MemoryMB, err = p.MemoryMB(ctx); err != nil {
		r.add("memory", true, "unknown: "+err.Error())
	} else {
		r.add("memory", true, fmt.Sprintf("%d MB", r.Facts.MemoryMB))
	}
	r.Facts.CPUs = p.CPUs()
	r.add("CPU", true, fmt.Sprintf("%d CPUs", r.Facts.CPUs))
	if r.Facts.DiskFreeMB, err = p.DiskFreeMB(ctx); err != nil {
		r.add("disk", true, "unknown: "+err.Error())
	} else {
		r.add("disk", true, fmt.Sprintf("%d MB free", r.Facts.DiskFreeMB))
	}
	if r.Facts.Connectors, err = p.Connectors(ctx); err != nil || r.Facts.Connectors == nil {
		r.Facts.Connectors = []string{}
	}
	r.add("connectors", true, listOr(r.Facts.Connectors))
}
