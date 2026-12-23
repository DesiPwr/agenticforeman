package scheduler

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/ship"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

const criteria = "## Acceptance criteria\n\n* It works"

func readyTicket(key string) tracker.Ticket {
	return tracker.Ticket{ID: "id-" + key, Key: key, Title: "Title " + key, URL: "https://l/" + key, Description: "Do it.\n\n" + criteria}
}

// fakeTracker is Linear: tickets in the ready state are listed until moved.
type fakeTracker struct {
	mu       sync.Mutex
	ready    []tracker.Ticket
	held     []tracker.Held
	blocked  []tracker.Blocked
	leftOut  []tracker.Held // listed by a keyed query alone, as picked tickets not ready
	state    map[string]string
	comments map[string][]string
	listErr  error
	// failNext fails that many ListReady calls with listErr, then lists
	// again as if the tracker were back; zero fails every call while
	// listErr is set.
	failNext int
	moveErr  error
	getErr   error // Get fails with it while set
	// linked, once set, is listed as each ticket's blocker links.
	linked map[string][]string
	// merged, when set, says a blocker's pull request merged, which the
	// real shipper follows by moving it to done in the tracker.
	merged func(key string) bool
	// links are the links Link made, as "XY-9 blocks DEV-1".
	links []string
	// lists counts ListReady calls: the scheduler lists once a pass, so a
	// test can wait for passes rather than for time.
	lists int
	// last is the query of the newest ListReady.
	last tracker.Query
}

func (f *fakeTracker) lastQuery() tracker.Query {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

func newTracker(keys ...string) *fakeTracker {
	f := &fakeTracker{state: map[string]string{}, comments: map[string][]string{}}
	for _, k := range keys {
		f.add(readyTicket(k))
	}
	return f
}

func (f *fakeTracker) add(t tracker.Ticket) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ready = append(f.ready, t)
	f.state[t.Key] = "Todo"
}

// block lists t as waiting on the tickets by, until unblock.
func (f *fakeTracker) block(t tracker.Ticket, by ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blocked = append(f.blocked, tracker.Blocked{Ticket: t, By: by})
}

// unblock lists a blocked ticket as ready.
func (f *fakeTracker) unblock(key string) {
	f.mu.Lock()
	i := slices.IndexFunc(f.blocked, func(b tracker.Blocked) bool { return b.Key == key })
	t := f.blocked[i].Ticket
	f.blocked = slices.Delete(slices.Clone(f.blocked), i, i+1)
	f.mu.Unlock()
	f.add(t)
}

// Link records from as blocking to, as Linear does: to is listed blocked
// by from until unblock.
func (f *fakeTracker) Link(_ context.Context, from, to string, kind tracker.LinkKind) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.links = append(f.links, from+" "+string(kind)+" "+to)
	if kind != tracker.LinkBlocks {
		return nil
	}
	i := slices.IndexFunc(f.ready, func(t tracker.Ticket) bool { return t.Key == to })
	if i < 0 {
		return fmt.Errorf("fake tracker: no ticket %s", to)
	}
	f.blocked = append(f.blocked, tracker.Blocked{Ticket: f.ready[i], By: []string{from}})
	f.ready = slices.Delete(slices.Clone(f.ready), i, i+1)
	return nil
}

func (f *fakeTracker) linksMade() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.links)
}

// link lists key's blocker links as by, finished or not; none removes
// them all.
func (f *fakeTracker) link(key string, by ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.linked == nil {
		f.linked = map[string][]string{}
	}
	f.linked[key] = by
}

func (f *fakeTracker) ListReady(_ context.Context, q tracker.Query) (tracker.ReadySet, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists++
	f.last = q
	if f.listErr != nil {
		err := f.listErr
		if f.failNext > 0 {
			if f.failNext--; f.failNext == 0 {
				f.listErr = nil
			}
		}
		return tracker.ReadySet{}, err
	}
	var set tracker.ReadySet
	for _, t := range f.ready {
		if f.state[t.Key] == q.State {
			set.Ready = append(set.Ready, t)
		}
	}
	set.Held = f.held
	f.listBlocked(&set, q)
	if f.linked != nil {
		set.Linked = maps.Clone(f.linked)
	}
	if q.Keyed() {
		set.LeftOut = f.leftOut
	}
	return set, nil
}

// listBlocked adds the blocked tickets to set, as Linear lists them: one
// whose every blocker is done (moved to Done, or merged when merged is
// set) is ready, no longer blocked. Called with mu held.
func (f *fakeTracker) listBlocked(set *tracker.ReadySet, q tracker.Query) {
	done := func(k string) bool { return f.state[k] == "Done" || (f.merged != nil && f.merged(k)) }
	for _, b := range f.blocked {
		if !slices.ContainsFunc(b.By, func(k string) bool { return !done(k) }) {
			if st := f.state[b.Key]; st == "" || st == q.State {
				set.Ready = append(set.Ready, b.Ticket)
			}
			continue
		}
		set.Blocked = append(set.Blocked, b)
	}
}

// Get reads one ticket the tracker has, in the state it is in now.
func (f *fakeTracker) Get(_ context.Context, key string) (tracker.Ticket, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return tracker.Ticket{}, f.getErr
	}
	for _, t := range f.ready {
		if t.Key == key {
			t.Status = f.state[key]
			return t, nil
		}
	}
	return tracker.Ticket{}, fmt.Errorf("fake tracker: no ticket %s", key)
}

func (f *fakeTracker) failLists(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listErr = err
}

func (f *fakeTracker) MoveTo(_ context.Context, key, state string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.moveErr != nil {
		return f.moveErr
	}
	f.state[key] = state
	return nil
}

// Comment fails on a cancelled context, as a call to Linear would.
func (f *fakeTracker) Comment(ctx context.Context, key, body string) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("fake tracker: %w", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.comments[key] = append(f.comments[key], body)
	return nil
}

func (f *fakeTracker) stateOf(key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state[key]
}

func (f *fakeTracker) commentsOn(key string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.comments[key]...)
}

type fakeSandboxes struct {
	mu        sync.Mutex
	failed    []string
	merged    []string
	ready     []string
	events    []string // "ready DEV-1", "merged DEV-1", in order
	services  []sandbox.Endpoint
	inStack   bool  // the stack shares one namespace with a check runner
	kept      bool  // every worktree is found as a stall kept it
	createErr error // returned with the worktree, as a stack that failed its health check is
	readyErr  error
	again     []string // "DEV-1 -qa1": worktrees made again on a new branch
	on        []string // "DEV-1 afm/dev-1": worktrees made on a branch the ticket already had
	dir       string   // a real worktree directory every sandbox gets, when set
	// unpushed are each ticket's commits its remote branch lacks,
	// and askedUnpushed each "key branch" Unpushed was asked about.
	unpushed      map[string][]string
	askedUnpushed []string
}

func (f *fakeSandboxes) CreateOn(ctx context.Context, key, branch string) (sandbox.Sandbox, error) {
	f.mu.Lock()
	f.on = append(f.on, key+" "+branch)
	f.mu.Unlock()
	sb, err := f.Create(ctx, key, "")
	sb.Branch = branch
	return sb, err
}

func (f *fakeSandboxes) madeOn() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.on...)
}

// The accessors below copy under mu: scheduler goroutines append to these
// fields while a test reads them.

func (f *fakeSandboxes) readied() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.ready)
}

func (f *fakeSandboxes) failedKeys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.failed)
}

func (f *fakeSandboxes) mergedKeys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.merged)
}

func (f *fakeSandboxes) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.events)
}

func (f *fakeSandboxes) madeAgain() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.again)
}

func (f *fakeSandboxes) CreateFresh(ctx context.Context, key, title, suffix string) (sandbox.Sandbox, error) {
	f.mu.Lock()
	f.again = append(f.again, key+" "+suffix)
	f.mu.Unlock()
	sb, err := f.Create(ctx, key, title)
	sb.Branch += suffix
	sb.Kept = false
	return sb, err
}

func (f *fakeSandboxes) Create(_ context.Context, key, title string) (sandbox.Sandbox, error) {
	sb := sandbox.Sandbox{Key: key, Branch: naming.Shapes{}.BranchName(key, title), Dir: "/wt/" + key, Kept: f.kept}
	if f.dir != "" {
		sb.Dir = f.dir
	}
	if f.services != nil {
		sb.Project, sb.Services = "afm1-"+strings.ToLower(key), f.services
	}
	if f.inStack {
		sb.Project, sb.InStack = "afm1-"+strings.ToLower(key), true
	}
	return sb, f.createErr
}

func (f *fakeSandboxes) Ready(_ context.Context, sb sandbox.Sandbox) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ready = append(f.ready, sb.Key)
	f.events = append(f.events, "ready "+sb.Key)
	return f.readyErr
}

func (f *fakeSandboxes) Fail(_ context.Context, sb sandbox.Sandbox) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed = append(f.failed, sb.Key)
	return "refs/afm/recovery/" + sb.Key + "/1", nil
}

const fakeChanged = " internal/a.go | 3 +++\n 1 file changed, 3 insertions(+)"

func (f *fakeSandboxes) Changed(_ context.Context, _ sandbox.Sandbox, _ string) (string, error) {
	return fakeChanged, nil
}

func (f *fakeSandboxes) Merged(_ context.Context, sb sandbox.Sandbox) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.merged = append(f.merged, sb.Key)
	f.events = append(f.events, "merged "+sb.Key)
	return nil
}

// turn is one scripted builder reply.
type turn struct {
	text      string
	err       error
	noSession bool // the agent died before the CLI named a session
}

const doneReport = "Built.\n\n```afm-report\n{\"status\": \"done\", \"summary\": \"did it\"}\n```"

// fakeBuilder answers Start and Resume from a per-ticket script (default: one
// done report). With hold set, every Start waits for release.
type fakeBuilder struct {
	mu        sync.Mutex
	scripts   map[string][]turn
	starts    []runtime.Request
	resumes   []runtime.Request
	running   int
	maxSeen   int
	hold      bool
	release   chan struct{}
	startedCh chan string
	onStart   func(key string) // runs as each Start begins, as an agent's first edits would
	onResume  func(key string) // runs as each Resume begins
	// resumeHold, when set, holds each Resume until it closes or the
	// turn's ctx ends; cancelled counts the turns ended by their ctx.
	resumeHold chan struct{}
	cancelled  int
}

func newBuilder() *fakeBuilder {
	return &fakeBuilder{scripts: map[string][]turn{}, release: make(chan struct{}), startedCh: make(chan string, 100)}
}

func (f *fakeBuilder) next(key string) turn {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.scripts[key]
	if len(s) == 0 {
		return turn{text: doneReport}
	}
	f.scripts[key] = s[1:]
	return s[0]
}

// keyOf is the ticket a worktree is for: /wt/DEV-1 here, or a real
// sandbox's lower-cased directory.
func keyOf(dir string) string { return strings.ToUpper(filepath.Base(dir)) }

func (f *fakeBuilder) Start(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	key := keyOf(req.Dir)
	f.mu.Lock()
	f.starts = append(f.starts, req)
	f.running++
	f.maxSeen = max(f.maxSeen, f.running)
	hold, onStart := f.hold, f.onStart
	f.mu.Unlock()
	if onStart != nil {
		onStart(key)
	}
	defer func() {
		f.mu.Lock()
		f.running--
		f.mu.Unlock()
	}()
	f.startedCh <- key
	if hold {
		select {
		case <-f.release:
		case <-ctx.Done():
			return runtime.Result{}, fmt.Errorf("fake builder: %w", ctx.Err())
		}
	}
	return f.reply(key)
}

func (f *fakeBuilder) Resume(ctx context.Context, req runtime.Request) (runtime.Result, error) {
	f.mu.Lock()
	f.resumes = append(f.resumes, req)
	onResume, hold := f.onResume, f.resumeHold
	f.mu.Unlock()
	if onResume != nil {
		onResume(keyOf(req.Dir))
	}
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			f.mu.Lock()
			f.cancelled++
			f.mu.Unlock()
			return runtime.Result{}, fmt.Errorf("fake builder: %w", ctx.Err())
		}
	}
	return f.reply(keyOf(req.Dir))
}

// turnsCancelled is how many Resumes ended on their ctx.
func (f *fakeBuilder) turnsCancelled() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cancelled
}

func (f *fakeBuilder) reply(key string) (runtime.Result, error) {
	t := f.next(key)
	res := runtime.Result{SessionID: "sess-" + key, Text: t.text, Report: runtime.ParseReport(t.text)}
	if t.noSession {
		res.SessionID = ""
	}
	return res, t.err
}

type fakeGate struct {
	mu       sync.Mutex
	outcomes map[string]review.Outcome
	after    map[string]review.Outcome // from a ticket's second review on
	inputs   []review.Input
	runs     map[string]int
	onRun    func(key string, run int) // runs as each review begins
	checks   review.CheckList
	// judge, when set, gives the outcome from the review's input, as the
	// real gate does.
	judge func(in review.Input, run int) review.Outcome
	// mergesBase, when set, has each review merge a moved base before its
	// checks through the input's MergeBase, as the real gate does.
	mergesBase bool
	// refuse, when set, fails a review with the error it gives, as a
	// runtime that refused the gate's turn does; nil lets the review run.
	refuse func(key string, run int) error
}

func (f *fakeGate) CheckList() review.CheckList { return f.checks }

// refused is refuse's answer for key's review number run, counting a
// refused review as a run so the next is run+1.
func (f *fakeGate) refused(key string, run int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refuse == nil {
		return nil
	}
	err := f.refuse(key, run)
	if err != nil {
		if f.runs == nil {
			f.runs = map[string]int{}
		}
		f.runs[key]++
	}
	return err
}

func (f *fakeGate) Run(ctx context.Context, in review.Input) (review.Outcome, error) {
	if f.mergesBase && in.MergeBase != nil {
		if _, err := in.MergeBase(ctx); err != nil {
			return review.Outcome{}, err
		}
	}
	// Its checks always pass, so QA and review begin, as the real gate
	// says through the input.
	if in.ChecksPassed != nil {
		in.ChecksPassed(ctx)
	}
	f.mu.Lock()
	onRun, run := f.onRun, f.runs[in.Key]+1
	f.mu.Unlock()
	if onRun != nil {
		onRun(in.Key, run)
	}
	if err := f.refused(in.Key, run); err != nil {
		return review.Outcome{}, err
	}
	f.mu.Lock()
	judge := f.judge
	if judge != nil {
		if f.runs == nil {
			f.runs = map[string]int{}
		}
		f.runs[in.Key]++
		f.inputs = append(f.inputs, in)
	}
	f.mu.Unlock()
	if judge != nil {
		return judge(in, run), nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inputs = append(f.inputs, in)
	if f.runs == nil {
		f.runs = map[string]int{}
	}
	f.runs[in.Key]++
	if o, ok := f.after[in.Key]; ok && f.runs[in.Key] > 1 {
		return o, nil
	}
	if o, ok := f.outcomes[in.Key]; ok {
		return o, nil
	}
	return review.Outcome{Passed: true}, nil
}

// fakeShipper opens PRs numbered from 100 and reports them merged or closed
// once a test marks them. Publishing again reuses the ticket's PR, as the
// real one finds the PR already open.
type fakeShipper struct {
	mu         sync.Mutex
	published  map[string]int
	publishes  map[string]int // calls, by ticket
	merged     map[int]bool
	closed     map[int]bool
	autoMerge  bool
	autoClose  bool // every pull request is closed unmerged as it opens
	publishErr map[string]error
	onMerge    func(key string) // called as a poll first reports key merged
	reported   map[string]bool
	works      map[string]ship.Work // the last work published, by ticket
	onPublish  func(key string)     // runs under mu as each publish is counted
	onRefused  func(key string)     // runs under mu as each publish fails with publishErr
	// polledMerged are the keys a poll reported merged. It has no part in
	// mu, so the tracker can read it under its own lock while a callback
	// run under mu takes the tracker's.
	polledMerged sync.Map
}

// mergedKey reports whether a poll reported key's pull request merged.
func (f *fakeShipper) mergedKey(key string) bool {
	_, ok := f.polledMerged.Load(key)
	return ok
}

func newShipper() *fakeShipper {
	return &fakeShipper{published: map[string]int{}, publishes: map[string]int{}, merged: map[int]bool{}, closed: map[int]bool{}, publishErr: map[string]error{}, reported: map[string]bool{}, works: map[string]ship.Work{}}
}

func (f *fakeShipper) work(key string) ship.Work {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.works[key]
}

func (f *fakeShipper) Publish(_ context.Context, t ship.Ticket, w ship.Work) (github.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.works[t.Key] = w
	if err := f.publishErr[t.Key]; err != nil {
		if f.onRefused != nil {
			f.onRefused(t.Key)
		}
		return github.PR{}, err
	}
	f.publishes[t.Key]++
	if f.onPublish != nil {
		f.onPublish(t.Key)
	}
	if n, ok := f.published[t.Key]; ok {
		return github.PR{Number: n, URL: fmt.Sprintf("https://github.com/o/r/pull/%d", n)}, nil
	}
	n := 100 + len(f.published)
	f.published[t.Key] = n
	if f.autoMerge {
		f.merged[n] = true
	}
	if f.autoClose {
		f.closed[n] = true
	}
	return github.PR{Number: n, URL: fmt.Sprintf("https://github.com/o/r/pull/%d", n)}, nil
}

// merge merges the ticket's pull request, as a person would.
func (f *fakeShipper) merge(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.merged[f.published[key]] = true
}

// close closes the ticket's pull request unmerged, as a person would.
func (f *fakeShipper) close(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed[f.published[key]] = true
}

func (f *fakeShipper) Poll(_ context.Context, waiting []ship.Waiting) (ship.Polled, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var p ship.Polled
	for _, w := range waiting {
		if f.merged[w.PR] {
			p.Merged = append(p.Merged, ship.Merged{Key: w.Key, PR: w.PR, Commit: "c"})
			f.polledMerged.Store(w.Key, true)
			if f.onMerge != nil && !f.reported[w.Key] {
				f.reported[w.Key] = true
				f.onMerge(w.Key)
			}
		}
		if f.closed[w.PR] {
			p.Closed = append(p.Closed, w)
		}
	}
	return p, nil
}

// FinishMerge has nothing to move: the fake's Poll never leaves a merge
// unmoved.
func (f *fakeShipper) FinishMerge(context.Context, ship.Unmoved) error { return nil }

// RecordNoChange is never reached: the fake's Publish always opens one.
func (f *fakeShipper) RecordNoChange(context.Context, string, *ship.NoChange) error { return nil }

func (f *fakeShipper) prOf(key string) (int, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.published[key]
	return n, ok
}
