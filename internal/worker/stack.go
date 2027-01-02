package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/link"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// StackFile is what a worker writes for its agents' hub about a ticket's
// stack, so the hub answers stack_test here, where the stack runs: the
// ticket and the stack's record.
type StackFile struct {
	Ticket string `json:"ticket"`
	// Repo is the ticket's repo, which the conductor's check queue reads
	// a check's measured use by.
	Repo  string              `json:"repo,omitempty"`
	Stack sandbox.StackStatus `json:"stack"`
}

// leaseRun starts the run name of a leased ticket's sandbox, before its
// lease's tag; a conductor's own runs are named otherwise.
const leaseRun = "w"

// LeaseTag is the start of a lease, as its ticket's stack is named by.
func LeaseTag(lease string) string { return strings.ToLower(shortLease(lease)) }

// LeaseTagOf is the tag of the lease a stack runs under, from its Compose
// project, and false for a stack no lease brought up.
func LeaseTagOf(project string) (string, bool) {
	rest, ok := strings.CutPrefix(project, leaseRun)
	tag, _, dash := strings.Cut(rest, "-")
	return tag, ok && dash && tag != ""
}

// prepareStack makes the ticket's worktree and brings its stack up as the
// conductor does, through a sandbox manager over a clone of the remote:
// the stack is the repo's, from the worktree, and its every step is
// recorded on the conductor.
func (j *job) prepareStack(ctx context.Context, root string) error {
	clone := filepath.Join(root, "repo")
	if _, err := git(ctx, root, "clone", "--quiet", j.g.Remote, clone); err != nil {
		return err
	}
	// The clone keeps no branch checked out, so the worktree may hold the
	// base under its own name for the gate.
	if _, err := git(ctx, clone, "checkout", "--quiet", "--detach"); err != nil {
		return err
	}
	mgr, err := sandbox.New(sandbox.Config{
		Repo: clone, Root: filepath.Join(root, "trees"), Base: j.g.Plan.Base, Remote: "origin",
		Run: leaseRun + LeaseTag(j.g.Lease), Stack: stackOf(j.g.Stack, j.g.Gate.CheckTimeout, j.w.cfg.Pack),
		Docker: j.w.cfg.Docker, Log: j.w.log,
		Record: func(ctx context.Context, _, kind, body string) {
			if _, err := j.remote.AppendEvent(ctx, eventOf(kind, body)); err != nil {
				j.w.log.Warn("record the ticket's stack", "ticket", j.g.Ticket.Key, "err", err)
			}
		},
	})
	if err != nil {
		return fmt.Errorf("make the ticket's sandbox: %w", err)
	}
	// Its in-stack checks wait in the conductor's check queue.
	mgr.SetAdmit(conductorQueue{c: j.w.c, lease: j.g.Lease, repo: j.g.Plan.Repo})
	j.mgr = mgr
	sb, err := mgr.CreateOn(ctx, j.g.Ticket.Key, j.g.Plan.Branch)
	j.sb, j.dir = sb, sb.Dir
	if err != nil {
		return fmt.Errorf("bring the ticket's stack up: %w", err)
	}
	return j.writeStackFile(filepath.Join(root, "stack.json"))
}

// stackRefusal is why this machine cannot bring the grant's stack up as the
// conductor would, "" when it can. A file in the pack is opened in
// this machine's own copy of the pack, which must be the conductor's
// version; the runner image must be here, as a worker does not build it.
// Refusing leaves the ticket to the conductor rather than build it here on
// another stack.
func (j *job) stackRefusal(ctx context.Context) string {
	s := j.g.Stack
	if s == nil {
		return ""
	}
	for i, f := range s.Files {
		if !inPack(s, i) {
			continue
		}
		pack := j.w.cfg.Pack
		if pack == "" {
			return fmt.Sprintf("this machine has no pack, and the stack's Compose file %s is in the conductor's pack %s; its owner starts it with the conductor's pack",
				f, s.PackVersion)
		}
		if ours := link.PackVersion(ctx, pack); ours != s.PackVersion {
			return fmt.Sprintf("this machine has pack %s and the conductor pack %s, which the stack's Compose file %s is in; its owner fetches and renders pack %s",
				orNone(ours), orNone(s.PackVersion), f, orNone(s.PackVersion))
		}
		if _, err := os.Stat(filepath.Join(pack, f)); err != nil {
			return fmt.Sprintf("this machine's pack at %s has no %s, the stack's Compose file: %v", pack, f, err)
		}
	}
	if s.RunnerImage == "" {
		return ""
	}
	d := j.w.cfg.Docker
	if d == nil {
		d = sandbox.CLI()
	}
	if _, err := d.Run(ctx, j.w.cfg.Home, "image", "inspect", "--format", "{{.Id}}", s.RunnerImage); err != nil {
		return fmt.Sprintf("this machine has no image %s, the stack's check runner, and afm does not build it on a worker; its owner builds it: %v",
			s.RunnerImage, err)
	}
	return ""
}

func inPack(s *workerproto.StackSpec, i int) bool { return i < len(s.InPack) && s.InPack[i] }

func orNone(v string) string {
	if v == "" {
		return "(none)"
	}
	return v
}

// stackOf is the grant's stack as the sandbox brings it up, its files in
// the pack named in this machine's pack at pack.
func stackOf(s *workerproto.StackSpec, timeout time.Duration, pack string) *sandbox.Stack {
	files := make([]string, len(s.Files))
	for i, f := range s.Files {
		if inPack(s, i) {
			f = filepath.Join(pack, f)
		}
		files[i] = f
	}
	st := &sandbox.Stack{Files: files, SetupService: s.SetupService, Setup: s.Setup, TestCommand: s.TestCommand, CheckTimeout: timeout,
		SetupChecks: slices.Clone(s.SetupChecks)}
	if s.RunnerImage != "" {
		st.Runner = &sandbox.Runner{Image: s.RunnerImage, Egress: s.RunnerEgress}
	}
	return st
}

// writeStackFile writes the stack's record for the agents' hub.
func (j *job) writeStackFile(path string) error {
	st := sandbox.StackStatus{Project: j.sb.Project, Health: sandbox.HealthHealthy, Dir: j.sb.Dir, InStack: j.sb.InStack}
	if j.mgr != nil {
		st = j.mgr.Healthy(j.sb)
	}
	if j.g.Stack != nil {
		st.TestCommand = j.g.Stack.TestCommand
		st.Timeout = j.g.Gate.CheckTimeout
	}
	b, err := json.Marshal(StackFile{Ticket: j.g.Ticket.Key, Repo: j.g.Plan.Repo, Stack: st})
	if err != nil {
		return fmt.Errorf("encode the stack's record: %w", err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return fmt.Errorf("write the stack's record: %w", err)
	}
	j.a.stackFile = path
	return nil
}

// teardown takes the ticket's stack and worktree down once its work here
// ends; its branch is on the remote.
func (j *job) teardown(ctx context.Context) {
	if j.mgr == nil || j.sb.Dir == "" {
		return
	}
	if err := j.mgr.Ready(context.WithoutCancel(ctx), j.sb); err != nil {
		j.w.log.Warn("take the ticket's stack down", "ticket", j.g.Ticket.Key, "err", err)
	}
}

// stackChecks are the grant's in-stack checks, which the gate runs in the
// ticket's stack here, as the conductor's gate does in its own.
func (j *job) stackChecks() ([]review.Check, review.InStack) {
	if j.mgr == nil || j.g.Stack == nil || j.g.Stack.RunnerImage == "" {
		return nil, nil
	}
	return gateStackChecks(j.g.Stack), inStack{j.mgr}
}

// gateStackChecks are s's in-stack checks as the gate runs them, those that
// prepare the stack marked so.
func gateStackChecks(s *workerproto.StackSpec) []review.Check {
	checks := make([]review.Check, 0, len(s.Checks))
	for _, c := range s.Checks {
		checks = append(checks, review.Check{Name: "in-stack: " + c, Command: c, PreparesStack: slices.Contains(s.SetupChecks, c)})
	}
	return checks
}

// stackNamer names a ticket's stack for the gate from the conductor's record
// of run's events, as sandbox.CurrentStack does; "" when it cannot be read.
func stackNamer(l checkrun.Lister, run int64) func(ctx context.Context, key string) string {
	return func(ctx context.Context, key string) string {
		evs, err := l.ListSubjectEvents(ctx, run, key, sandbox.EventStack)
		if err != nil {
			return ""
		}
		return sandbox.CurrentStack(sandbox.StackEvents(evs))
	}
}

// inStack runs the gate's in-stack checks in the ticket's stack here.
type inStack struct{ m *sandbox.Manager }

func (s inStack) RunInStack(ctx context.Context, key, name, command string, timeout time.Duration) (sandbox.CheckRun, error) {
	return s.m.StackCheck(ctx, key, name, command, "gate", timeout) //nolint:wrapcheck // sandbox errors name the ticket
}
