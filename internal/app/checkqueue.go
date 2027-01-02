package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// The conductor's check queue: every in-stack check of a run, the
// gate's and the builders' run_check alike, waits in it for room on the
// machine it runs on. A run's queue holds the checks on this machine; it
// shares them with every other run and server here through a lock file
// under the afm home, so together they never admit more than fits.

// checkLedgerPath is the lock file the afm servers on this machine share,
// under the afm home, whichever store under it each server keeps. A store
// kept elsewhere, as a test's, keeps its ledger beside it.
func checkLedgerPath(home, storePath string) string {
	afm := filepath.Join(home, ".afm")
	if rel, err := filepath.Rel(afm, storePath); home == "" || err != nil || strings.HasPrefix(rel, "..") {
		afm = filepath.Dir(storePath)
	}
	return filepath.Join(afm, "capacity", "checks.json")
}

// thisMachine is the conductor's own machine as a ticket's wait names it.
func thisMachine() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "this machine"
	}
	name, _, _ := strings.Cut(h, ".")
	return name
}

// newCheckQueue is a run's queue for the checks on machine, this one,
// reading its room with room, sharing its checks through the ledger at
// path as owner.
func newCheckQueue(st *store.Store, machine, path, owner string,
	room func(context.Context) (capacity.MachineRoom, error), log *slog.Logger) *capacity.CheckQueue {
	return capacity.NewCheckQueue(capacity.CheckQueueConfig{
		Local:  machine,
		Shared: &capacity.Ledger{Path: path, Owner: owner},
		Room: func(ctx context.Context, m string) (capacity.MachineRoom, error) {
			if m != machine {
				return capacity.MachineRoom{}, fmt.Errorf("%s is not this machine", m)
			}
			return room(ctx)
		},
		Usage: checkUsage(st), Record: recordCheckUsage(st, log), Rank: checkRank(st),
		Note: noteRoomWait(st, log), Log: log,
	})
}

// runCheckQueue is the run's queue for its checks on this machine, and
// what has its sandboxes and run_check wait in it.
func runCheckQueue(st *store.Store, r store.Run, storePath string, docker capacity.DockerReader, log *slog.Logger) sandbox.Admitter {
	home, _ := os.UserHomeDir()
	machine := thisMachine()
	// Each queue is its own owner in the lock file: the run's and every
	// agent's hub keep one for the same run, sometimes in one process.
	owner := fmt.Sprintf("%s run %d queue %s", storePath, r.ID, rand.Text()[:8])
	q := newCheckQueue(st, machine, checkLedgerPath(home, storePath), owner, localRoom(docker), log)
	return checkAdmitter{q: q, machine: machine, run: r.ID, runRepo: r.Repo, repo: repoOfTicket(st, r)}
}

// stackDocker reads Docker's memory for the check queue when any of the
// run's repos has a stack, and is nil, Docker unread, when none has.
func stackDocker(o cli.RunOptions, lanes []cli.RunOptions) capacity.DockerReader {
	if !hasStack(o, lanes) {
		return nil
	}
	return dockerReader{}
}

// localRoom reads this machine's room: its cores and Docker's free memory,
// unknown without a Docker reader. A reading is kept a few seconds, as
// docker stats takes about two.
func localRoom(docker capacity.DockerReader) func(context.Context) (capacity.MachineRoom, error) {
	var mu sync.Mutex
	var last capacity.MachineRoom
	var at time.Time
	return func(ctx context.Context) (capacity.MachineRoom, error) {
		mu.Lock()
		defer mu.Unlock()
		if !at.IsZero() && time.Since(at) < 3*time.Second {
			return last, nil
		}
		r := capacity.MachineRoom{Cores: runtime.NumCPU(), DockerFree: capacity.Unknown}
		// Docker's memory that cannot be read is not checked, as the
		// capacity gate's machine readings are not: holding every check
		// for good on a failed read would stop the run.
		if docker != nil {
			if d, err := docker.ReadDocker(ctx); err == nil {
				r.DockerFree, r.Checks = max(d.Total-d.Used, 0), d.Checks
			}
		}
		last, at = r, time.Now()
		return r, nil
	}
}

// checkAdmitter has a sandbox's or run_check's in-stack checks wait in the
// queue for machine. runRepo is the run's own repo.
type checkAdmitter struct {
	q       *capacity.CheckQueue
	machine string
	run     int64
	runRepo string
	repo    func(ctx context.Context, key string) string
}

func (a checkAdmitter) AdmitCheck(ctx context.Context, key, name string) (func(context.Context, sandbox.CheckRun), error) {
	repo := a.repo(ctx, key)
	release, err := a.q.Admit(ctx, capacity.CheckAsk{Machine: a.machine, Run: a.run, Repo: repo, Key: key, Check: queuedName(name),
		Stack: laneProject(a.run, a.runRepo, repo, key)})
	if err != nil {
		return nil, err //nolint:wrapcheck // it names the check and the machine
	}
	return func(ctx context.Context, rc sandbox.CheckRun) { release(ctx, useOf(rc)) }, nil
}

// oneTest is the name the queue measures every agent's one test in the
// stack by: each test's own name would be new, and so run alone, nearly
// every time.
const oneTest = "one test"

// queuedName is the name a check waits and is measured under: a one test,
// "test <name>", is any one test.
func queuedName(name string) string {
	if strings.HasPrefix(name, "test ") {
		return oneTest
	}
	return name
}

// useOf is what a check's run measured.
func useOf(rc sandbox.CheckRun) capacity.CheckUse {
	return capacity.CheckUse{CoresAvg: rc.Cores, CoresPeak: rc.CoresPeak, MemoryPeak: rc.MemoryPeak}
}

// useCheckQueue has every repo's sandboxes in the run wait in a's queue
// before each in-stack check.
func useCheckQueue(deps scheduler.Deps, a sandbox.Admitter) {
	for _, s := range allSandboxes(deps) {
		if u, ok := s.(interface{ SetAdmit(sandbox.Admitter) }); ok {
			u.SetAdmit(a)
		}
	}
}

// repoOfTicket is the repo a ticket of run r builds in, the run's own when
// the store does not say.
func repoOfTicket(st *store.Store, r store.Run) func(ctx context.Context, key string) string {
	return func(ctx context.Context, key string) string {
		if t, err := st.GetTicket(ctx, r.ID, key); err == nil && t.Repo != "" {
			return t.Repo
		}
		return r.Repo
	}
}

// checkUsage reads a check's measured use for the queue; one never
// measured, or that cannot be read, is none.
func checkUsage(st *store.Store) func(ctx context.Context, repo, check string) (capacity.CheckUse, bool) {
	return func(ctx context.Context, repo, check string) (capacity.CheckUse, bool) {
		u, err := st.CheckUsage(ctx, repo, check)
		if err != nil {
			return capacity.CheckUse{}, false
		}
		return capacity.CheckUse{CoresAvg: u.CoresAvg, CoresPeak: u.CoresPeak, MemoryPeak: u.MemoryPeak}, true
	}
}

// recordCheckUsage keeps what a check measured beside the stack peaks.
func recordCheckUsage(st *store.Store, log *slog.Logger) func(ctx context.Context, repo, check string, u capacity.CheckUse) {
	return func(ctx context.Context, repo, check string, u capacity.CheckUse) {
		err := st.RecordCheckUsage(context.WithoutCancel(ctx), repo, check,
			store.CheckUsage{CoresAvg: u.CoresAvg, CoresPeak: u.CoresPeak, MemoryPeak: u.MemoryPeak})
		if err != nil && log != nil {
			log.Warn("record a check's measured use", "repo", repo, "check", check, "err", err)
		}
	}
}

// checkRank is a waiting check's place: a ticket with an open pull request
// first, then its place in its run's approved plan; a ticket the plan does
// not hold goes after every one it does.
func checkRank(st *store.Store) func(ctx context.Context, a capacity.CheckAsk) capacity.Rank {
	return func(ctx context.Context, a capacity.CheckAsk) capacity.Rank {
		r := capacity.Rank{Order: math.MaxInt32}
		if t, err := st.GetTicket(ctx, a.Run, a.Key); err == nil {
			r.OpenPR = t.PR != 0
		}
		saved, err := st.GetPlan(ctx, a.Run)
		if err != nil {
			return r
		}
		p, err := plan.Load(saved.Body)
		if err != nil {
			return r
		}
		for i, e := range p.Tickets {
			if strings.EqualFold(e.Key, a.Key) {
				r.Order = i
				break
			}
		}
		return r
	}
}

// noteRoomWait records a check waiting in the queue on its ticket as a
// capacity wait, as the disk guard records one, and its start as the wait
// cleared.
func noteRoomWait(st *store.Store, log *slog.Logger) func(ctx context.Context, a capacity.CheckAsk, reason string) {
	return func(ctx context.Context, a capacity.CheckAsk, reason string) {
		kind, body := scheduler.EventCapacityCleared, map[string]string{}
		if reason != "" {
			kind, body = scheduler.EventCapacityWaiting, map[string]string{"check": capacity.CheckRoom, "reason": reason}
		}
		b, err := json.Marshal(body)
		if err == nil {
			_, err = st.AppendEvent(ctx, store.Event{RunID: a.Run, Kind: kind, Subject: a.Key, Body: string(b)})
		}
		if err != nil && log != nil {
			log.Warn("record a check waiting for room", "ticket", a.Key, "err", err)
		}
	}
}
