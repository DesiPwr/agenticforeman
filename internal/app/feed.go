package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Feed is this server's part of the operator feed: every item of
// the latest inbox, said the same way, so afm inbox, the menu's count and
// the feed never disagree. Items that wait on no person (a pull request
// waiting on CI or its turn, a ticket behind a lease) are what is merging.
// The API server orders it and joins the other servers' parts.
func (b *backend) Feed(ctx context.Context) (api.Feed, error) {
	items, err := b.Inbox(ctx, api.Latest)
	if err != nil {
		return api.Feed{}, err
	}
	return b.feedOf(ctx, items)
}

func (b *backend) feedOf(ctx context.Context, items []api.InboxItem) (api.Feed, error) {
	fc := &feedReads{b: b, runs: map[int64]store.Run{}, plans: map[int64]*plan.Plan{}}
	out := api.Feed{Items: []api.FeedItem{}, Merging: []api.FeedMerge{}}
	for _, it := range items {
		if waits, ok := mergingWait(it); ok {
			out.Merging = append(out.Merging, fc.merging(ctx, it, waits))
			if it.Kind == "ci" || it.Kind == api.InboxLease {
				continue
			}
		}
		fi, err := fc.item(ctx, it)
		if err != nil {
			return api.Feed{}, err
		}
		out.Items = append(out.Items, fi)
	}
	notes, err := b.resolvedNotes(ctx)
	if err != nil {
		return api.Feed{}, err
	}
	out.Resolved = notes
	return out, nil
}

// mergingWait is what an inbox item of a pull request, or of a ticket
// behind a lease, waits on: ready, approval, ci or order.
func mergingWait(it api.InboxItem) (string, bool) {
	switch it.Kind {
	case "merge":
		return "ready", true
	case "review":
		return "approval", true
	case api.InboxLease:
		return "order", true
	case "ci":
		if inOrder(it.Reason) {
			return "order", true
		}
		return "ci", true
	}
	return "", false
}

// inOrder reports whether a wait on CI is the merge line's or another
// ticket's, as turn.String and the CI fix rounds say them.
func inOrder(why string) bool {
	for _, p := range []string{"waits its turn", "next in line", "waits on ", "waits for ", "stepped out of the merge line", scheduler.CIFixWaits} {
		if strings.HasPrefix(why, p) {
			return true
		}
	}
	return false
}

// feedReads are the runs and plans one feed read looked up, each once.
type feedReads struct {
	b     *backend
	runs  map[int64]store.Run
	plans map[int64]*plan.Plan
}

func (fc *feedReads) run(ctx context.Context, id int64) (store.Run, error) {
	if r, ok := fc.runs[id]; ok || id == 0 {
		return r, nil
	}
	r, err := fc.b.st.GetRun(ctx, id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return store.Run{}, err //nolint:wrapcheck // the store says what it was doing
	}
	fc.runs[id] = r
	return r, nil
}

func (fc *feedReads) plan(ctx context.Context, run int64) (*plan.Plan, error) {
	if p, ok := fc.plans[run]; ok {
		return p, nil
	}
	p, _, err := fc.b.runPlan(ctx, run)
	if err != nil {
		return nil, err
	}
	fc.plans[run] = &p
	return &p, nil
}

// unblocks is how many tickets go on once keys of run do: keys, and those
// of its plan that wait for them and have not ended.
func (fc *feedReads) unblocks(ctx context.Context, run int64, keys []string) (int, error) {
	if run == 0 || len(keys) == 0 {
		return len(keys), nil
	}
	p, err := fc.plan(ctx, run)
	if err != nil {
		return 0, err
	}
	tickets, err := fc.b.st.ListTickets(ctx, run)
	if err != nil {
		return 0, err //nolint:wrapcheck // the store says what it was doing
	}
	ended := map[string]bool{}
	for _, t := range tickets {
		ended[t.Key] = slices.Contains(endStates, t.State)
	}
	n := 0
	seen := map[string]bool{}
	for _, k := range keys {
		if seen[k] {
			continue
		}
		seen[k] = true
		n += 1 + unblocks(p, k, ended)
	}
	return n, nil
}

// merging is an item as what is merging, with what it waits on.
func (fc *feedReads) merging(ctx context.Context, it api.InboxItem, waits string) api.FeedMerge {
	r, _ := fc.run(ctx, it.RunID)
	return api.FeedMerge{Run: it.RunID, Epic: r.Epic, Ticket: it.Ticket, PR: it.PR, URL: it.URL, Waits: waits,
		Why: cmp.Or(it.Reason, firstLine(it.Text)), Since: it.Since}
}

// item is an inbox item as a feed item: its title, why it waits, what it
// unblocks, since when, and its options.
func (fc *feedReads) item(ctx context.Context, it api.InboxItem) (api.FeedItem, error) {
	r, err := fc.run(ctx, it.RunID)
	if err != nil {
		return api.FeedItem{}, err
	}
	fi := api.FeedItem{ID: api.FeedID(it), Kind: it.Kind, Ticket: it.Ticket, Epic: r.Epic, Run: it.RunID, PR: it.PR, URL: it.URL,
		Decision: it.Decision, Title: firstLine(it.Text), Why: it.Reason, Since: it.Since, Details: it.Text, Options: []api.FeedOption{}}
	if err := fc.dress(ctx, &fi, it, r); err != nil {
		return api.FeedItem{}, err
	}
	fi.Why = cmp.Or(fi.Why, "it waits on a person")
	for _, o := range fi.Options {
		fi.Typed = fi.Typed || o.Text != api.TextNone
	}
	return fi, nil
}

// dress fills what each kind says of itself.
func (fc *feedReads) dress(ctx context.Context, fi *api.FeedItem, it api.InboxItem, r store.Run) error {
	switch it.Kind {
	case "decision", api.InboxAnswerNotApplied:
		return fc.decision(ctx, fi)
	case api.InboxCriteriaEdit:
		dressCriteriaEdit(fi, it)
	case "plan":
		return fc.planItem(ctx, fi, r)
	case "question", "message":
		return fc.message(ctx, fi, it)
	case "merge", "review", "stuck", "circular", "held", "stalled", api.InboxLowDisk:
		return fc.ticket(ctx, fi, it)
	case api.InboxPinned:
		dressPinned(fi, it)
	case "tracker":
		fi.Title = fmt.Sprintf("Run %d stopped filing tickets in the tracker", it.RunID)
		fi.Options = []api.FeedOption{dismissOption("lets the run file again")}
	case api.InboxDisk:
		fi.Why = "disk space is low, which stops new work"
		fi.Options = []api.FeedOption{gcOption()}
	case api.InboxDocument:
		fi.Why = "a followed requirements document changed; its intake page takes it in"
		if v := it.Version; v != nil && v.From != "" {
			fi.Why = "a new version changed requirements; nothing moves in the tracker until a person decides"
			fi.Options = []api.FeedOption{
				{ID: "approve", Label: "Approve", Recommended: true, Why: "does what the report recommends", Undo: true},
				{ID: "dismiss", Label: "Dismiss", Text: api.TextRequired, Undo: true},
			}
		}
	case api.InboxBaseRed, api.InboxBaseCancelled:
		fi.Why = "pull requests merging into " + it.Subject + " wait until its CI is green again"
	case api.InboxGitHubLimit:
		fi.Why = "afm reads GitHub less until the allowance resets"
	case api.InboxUnplaced:
		fi.Title, fi.Unblocks = fmt.Sprintf("%s needs a project for its repo", it.Ticket), 1
		fi.Why = "no kept project holds its repo, so no run builds it"
	case api.InboxUsageLimit:
		return fc.usage(ctx, fi, r)
	case api.InboxMachineAlert, api.InboxMachineSlots:
		dressMachineItem(fi, it)
	case inboxStaleImage:
		dressStaleImage(fi)
	}
	return nil
}

func (fc *feedReads) decision(ctx context.Context, fi *api.FeedItem) error {
	d, err := fc.b.st.PersonDecisionByID(ctx, fi.Decision)
	if err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	held := d.Hold
	if len(held) == 0 {
		held = d.Tickets
	}
	if len(d.Tickets) > 0 {
		fi.Ticket = d.Tickets[0]
	}
	if fi.Unblocks, err = fc.unblocks(ctx, d.RunID, held); err != nil {
		return err
	}
	if fi.Kind == api.InboxAnswerNotApplied {
		fi.Title = "Apply the answer to: " + firstLine(d.Question)
		fi.Why = "afm could not apply the answer itself"
		fi.Since = timeOrNil(d.AnsweredAt)
		fi.Options = []api.FeedOption{{ID: "applied", Label: "I applied it by hand", Text: api.TextRequired, Undo: true}}
		return nil
	}
	fi.Title = firstLine(d.Question)
	fi.Why = "afm asks a person to decide"
	if len(held) > 0 {
		fi.Why += "; it holds " + strings.Join(held, ", ")
	}
	fi.Since = timeOrNil(d.CreatedAt)
	for i, o := range d.Options {
		opt := api.FeedOption{ID: strconv.Itoa(i + 1), Label: o, Text: api.TextOptional, Undo: true}
		if i+1 == d.Recommended {
			opt.Recommended, opt.Why = true, d.Reason
		}
		fi.Options = append(fi.Options, opt)
	}
	return nil
}

func dressCriteriaEdit(fi *api.FeedItem, it api.InboxItem) {
	fi.Title = it.Ticket + ": change its acceptance criteria"
	fi.Options = []api.FeedOption{
		{ID: "made", Label: "I made the change", Undo: true},
		{ID: "retry", Label: "Try again", Why: "afm writes the change to the ticket", Undo: true},
	}
}

// planItem dresses a plan waiting for approval, read as saved: it has not
// been approved, so runPlan holds nothing by it.
func (fc *feedReads) planItem(ctx context.Context, fi *api.FeedItem, r store.Run) error {
	saved, err := fc.b.st.GetPlan(ctx, r.ID)
	if err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	p, err := plan.Load(saved.Body)
	if err != nil {
		return fmt.Errorf("read run %d's plan: %w", r.ID, err)
	}
	fi.Title = fmt.Sprintf("Approve run %d's plan (%s, %d %s)", r.ID, r.Epic, len(p.Tickets), plural(len(p.Tickets), "ticket", "tickets"))
	fi.Why = "the run starts only once a person approves its plan"
	fi.Unblocks, fi.Since = len(p.Tickets), timeOrNil(r.StartedAt)
	fi.Options = []api.FeedOption{
		{ID: "approve", Label: "Approve", Recommended: true, Why: "afm's architect made it from the tickets; approving starts the run", Undo: true},
		{ID: "reject", Label: "Reject", Text: api.TextRequired, Undo: true},
		{ID: "dismiss", Label: "Dismiss", Text: api.TextRequired, Undo: true},
	}
	if f := p.Foundation; f != nil && f.Decision == "" {
		// The plan proposes a foundation: approving says which shape.
		fi.Details = fmt.Sprintf("Proposed foundation: %s\nAs planned: %s\nWith the foundation: %s", f.Title, f.PlannedText(), f.WithSplitText())
		fi.Options = append([]api.FeedOption{
			{ID: optionApproveSplit, Label: "Approve with the foundation", Recommended: true, Undo: true,
				Why: fmt.Sprintf("files %q and builds it first, then %d at once", f.Title, f.WithSplit.Peak)},
			{ID: optionApproveAsPlanned, Label: "Approve as planned", Undo: true, Why: f.PlannedText() + "; the foundation is not offered again"},
		}, fi.Options[1:]...)
	}
	return nil
}

// The feed's options approving a plan that proposes a foundation.
const (
	optionApproveSplit     = "approve-split"
	optionApproveAsPlanned = "approve-as-planned"
)

func (fc *feedReads) message(ctx context.Context, fi *api.FeedItem, it api.InboxItem) error {
	m, err := fc.b.operatorMessage(ctx, it.RunID, it.Message)
	if err != nil {
		return err
	}
	fi.Since = timeOrNil(m.CreatedAt)
	fi.Why = m.From + " wrote to you"
	if it.Kind == "question" {
		fi.Why = m.From + " asks you"
		if fi.Unblocks, err = fc.unblocks(ctx, it.RunID, slices.DeleteFunc([]string{it.Ticket}, func(k string) bool { return k == "" })); err != nil {
			return err
		}
	}
	fi.Options = []api.FeedOption{{ID: "reply", Label: "Reply", Text: api.TextRequired, Undo: true,
		Why: "sends your text to " + m.From + "; from the command line: " + replyHint(it.RunID, m.ID)}}
	return nil
}

// ticket dresses the items of one ticket: its pull request, or its hold.
func (fc *feedReads) ticket(ctx context.Context, fi *api.FeedItem, it api.InboxItem) error {
	n, err := fc.unblocks(ctx, it.RunID, []string{it.Ticket})
	if err != nil {
		return err
	}
	fi.Unblocks = n
	switch it.Kind {
	case "merge":
		fi.Title = fmt.Sprintf("Merge %s: pull request #%d", it.Ticket, it.PR)
		fi.Why = "its pull request is ready to merge; afm never merges on its own"
		fi.Options = []api.FeedOption{{ID: "merge", Label: "Merge", Recommended: true, Why: "CI and afm's checks passed and it is approved"}}
	case "review":
		fi.Title = fmt.Sprintf("Get %s's pull request #%d approved", it.Ticket, it.PR)
		fi.Options = []api.FeedOption{{ID: "ask", Label: "Ask someone to approve it", Text: api.TextRequired}}
	case "held", "stalled":
		fi.Title = fmt.Sprintf("%s is %s", it.Ticket, it.Kind)
		if fi.Since == nil {
			fi.Since = fc.b.heldSince(ctx, it.RunID, it.Ticket)
		}
		fi.Options = []api.FeedOption{{ID: "resume", Label: "Resume", Text: api.TextOptional, Undo: true}}
		if it.ID != "" {
			fi.Options = append(fi.Options, dismissOption("leaves the ticket as it is"))
		}
	case api.InboxLowDisk:
		fi.Title = it.Ticket + " waits for disk space"
		fi.Options = []api.FeedOption{gcOption()}
	default: // stuck, circular
		fi.Title = fmt.Sprintf("%s's pull request #%d needs a person", it.Ticket, it.PR)
	}
	return nil
}

func (fc *feedReads) usage(ctx context.Context, fi *api.FeedItem, r store.Run) error {
	tickets, err := fc.b.st.ListTickets(ctx, r.ID)
	if err != nil {
		return err //nolint:wrapcheck // the store says what it was doing
	}
	var waiting []string
	for _, t := range tickets {
		if t.State == scheduler.StateQueued || t.State == "" {
			fi.Unblocks++
		}
		if _, ok := scheduler.UsageWaitFigure(t.Waits); ok && t.State == scheduler.StateQueued {
			waiting = append(waiting, t.Key)
		}
	}
	fi.Title = fmt.Sprintf("Run %d starts no new ticket on the conductor: its plan usage is over the limit", r.ID)
	if len(waiting) > 0 {
		// A refusal says so whatever the server's reading.
		fi.Title = fmt.Sprintf("Run %d %s: %s", r.ID, scheduler.WaitPlanUsage, strings.Join(waiting, ", "))
	}
	return nil
}

func dismissOption(does string) api.FeedOption {
	return api.FeedOption{ID: "dismiss", Label: "Dismiss", Why: does, Text: api.TextRequired, Undo: true}
}

func gcOption() api.FeedOption {
	return api.FeedOption{ID: "gc", Label: "Reclaim finished sandboxes"}
}

// heldSince is when the ticket's newest hold or stall was recorded.
func (b *backend) heldSince(ctx context.Context, run int64, key string) *time.Time {
	evs, err := b.st.ListSubjectEvents(ctx, run, key, heldKinds...)
	if err != nil || len(evs) == 0 {
		return nil
	}
	return timeOrNil(evs[len(evs)-1].CreatedAt)
}

// operatorMessage is the message id of run to the operator.
func (b *backend) operatorMessage(ctx context.Context, run, id int64) (store.Message, error) {
	ms, err := b.st.ListMessages(ctx, run)
	if err != nil {
		return store.Message{}, err //nolint:wrapcheck // the store says what it was doing
	}
	i := slices.IndexFunc(ms, func(m store.Message) bool { return m.ID == id })
	if i < 0 {
		return store.Message{}, fmt.Errorf("message %d of run %d: %w", id, run, api.ErrNotFound)
	}
	return ms[i], nil
}

// resolvedNotes are what afm resolves itself instead of raising it: the
// tracker's rate limit, which it waits out, and tickets whose repo a kept
// project holds now, which the next plan routes there.
func (b *backend) resolvedNotes(ctx context.Context) ([]api.FeedNote, error) {
	out := []api.FeedNote{}
	if limit := b.trackerLimit(time.Local); limit != "" {
		out = append(out, api.FeedNote{Kind: "tracker_limit", Text: limit + "; afm waits it out and retries"})
	}
	_, routed, err := b.splitUnplaced(ctx)
	if err != nil {
		return nil, err
	}
	for _, u := range routed {
		out = append(out, api.FeedNote{Kind: "routed", Ticket: u.Ticket, At: timeOrNil(u.CreatedAt),
			Text: fmt.Sprintf("a kept project holds %s now, so the next plan of %s builds it there", u.Repo, u.Ticket)})
	}
	return out, nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
