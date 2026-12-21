package review

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/gatenotes"
)

// reviewRound is one round past its checks: when the gate started, which
// round, whether it is the last, what the last round found, the open ticket
// requests, and each check's result with the commit it holds on.
type reviewRound struct {
	started time.Time
	round   int
	last    bool
	prev    previous
	reqs    []Requested
	ran     []gatenotes.Ran
}

// qaResult is one QA run: its findings, those kept after the ones set aside
// under open ticket requests, the set-aside ones and the requests they wait
// on, the criteria it left for the CI step, and whether it edited the
// worktree. The zero value is QA left out.
type qaResult struct {
	findings, kept, aside []Finding
	waits                 []Requested
	ciStep                []CIStep
	edited                bool
}

// skipsQA says afm's own QA is left out: the pack's gate skill traces the
// criteria itself.
func (g *Gate) skipsQA() bool { return g.cfg.GateSkill != "" && g.cfg.GateSkipsQA }

// withQA says the gate skill runs alongside QA rather than after it.
func (g *Gate) withQA() bool { return g.cfg.GateSkill != "" && g.cfg.GateWithQA && !g.skipsQA() }

// gateCap is how long the gate skill may run; zero is no cap.
func (g *Gate) gateCap() time.Duration {
	if g.cfg.GateSkill == "" {
		return 0
	}
	return g.cfg.GateTimeCap
}

// qaStep runs QA, unless it is left out, and records its findings.
func (g *Gate) qaStep(ctx context.Context, in Input, rr reviewRound) (qaResult, error) {
	if g.skipsQA() {
		return qaResult{}, nil
	}
	qa, ciStep, edited, err := g.qa(ctx, in, rr.prev.qa, rr.reqs)
	if err != nil {
		return qaResult{}, err
	}
	g.record(ctx, in.Key, EventQAFindings, Recorded{Started: rr.started, Round: rr.round, Findings: qa, CIStep: ciStep})
	q := qaResult{findings: qa, ciStep: ciStep, edited: edited}
	q.kept, q.aside, q.waits = setAside(qa, rr.reqs)
	if edited {
		q.kept, q.aside, q.waits = qa, nil, nil
	}
	return q, nil
}

// reviewStep runs the review and records its findings.
func (g *Gate) reviewStep(ctx context.Context, in Input, rr reviewRound) (gateVerdict, error) {
	v, err := g.review(ctx, in, rr)
	if err != nil {
		return gateVerdict{}, err
	}
	g.record(ctx, in.Key, EventReviewFindings, Recorded{Started: rr.started, Round: rr.round, Findings: v.findings, Marker: v.marker,
		Incomplete: v.incomplete, Skipped: v.skipped, Allowed: v.allowed, Evidence: v.evidence, Dropped: v.dropped})
	logDropped(ctx, in.Key, v.dropped)
	return v, nil
}

// together runs QA and the gate skill at once. The round is settled only
// when both have ended; a must-fix from either goes to one fix round, which
// both re-check. QA editing the worktree fails it without a fix round, as
// when QA runs first.
func (g *Gate) together(ctx context.Context, in *Input, rr reviewRound) (Outcome, previous, string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		q    qaResult
		qErr error
		wg   sync.WaitGroup
	)
	wg.Go(func() {
		if q, qErr = g.qaStep(ctx, *in, rr); qErr != nil {
			cancel()
		}
	})
	v, vErr := g.reviewStep(ctx, *in, rr)
	if vErr != nil {
		cancel()
	}
	wg.Wait()
	// QA's own error first: a review cancelled for it is not the cause.
	if qErr != nil {
		return Outcome{Rounds: rr.round}, rr.prev, "", qErr
	}
	if vErr != nil {
		return Outcome{Rounds: rr.round}, rr.prev, "", vErr
	}
	if q.edited {
		return Outcome{Rounds: rr.round, QAFindings: q.findings}, rr.prev, "", nil
	}
	kept, aside, waits := setAside(v.findings, rr.reqs)
	qaOpen, open := openFindings(q.kept), openFindings(kept)
	out := Outcome{Rounds: rr.round, QAFindings: q.findings, Findings: v.findings, CIStep: q.ciStep, Suggested: v.suggested}
	if len(qaOpen)+len(open) == 0 {
		return settled(out, v.incomplete, append(q.aside, aside...), mergeWaits(q.waits, waits)), rr.prev, "", nil
	}
	if rr.last {
		return out, rr.prev, "", nil
	}
	var fix strings.Builder
	if len(qaOpen) > 0 {
		fix.WriteString(qaFixPrompt(qaOpen))
	}
	if len(open) > 0 {
		if fix.Len() > 0 {
			fix.WriteString("\n")
		}
		fix.WriteString(findingsPrompt(open))
	}
	return Outcome{}, previous{qa: q.findings, review: v.findings}, fix.String(), nil
}

// skillRun is how this round invokes the gate skill: its line with the
// pack's flags for the ran-checks file and the notes folder added, the
// reviewer's flags letting it write in that folder and nowhere else, and
// the folder.
type skillRun struct {
	line  string
	args  []string
	notes string
}

// skillRun makes the ticket's notes folder and, when the pack asks for it,
// writes the ran-checks file for the commit under review.
func (g *Gate) skillRun(ctx context.Context, in Input, ran []gatenotes.Ran) (skillRun, error) {
	notes, err := gatenotes.Notes(ctx, in.Dir, in.Key)
	if err != nil {
		return skillRun{}, fmt.Errorf("review %s: %w", in.Key, err)
	}
	s := skillRun{line: strings.TrimSpace(g.cfg.GateSkill), notes: notes}
	if g.cfg.GateRanArg != "" {
		head, err := git(ctx, in.Dir, "rev-parse", "HEAD")
		if err != nil {
			return skillRun{}, fmt.Errorf("review %s: the commit under review: %w", in.Key, err)
		}
		path, err := gatenotes.WriteRan(ctx, in.Dir, in.Key, strings.TrimSpace(head), ran)
		if err != nil {
			return skillRun{}, fmt.Errorf("review %s: %w", in.Key, err)
		}
		s.line += " " + g.cfg.GateRanArg + " " + path
	}
	if g.cfg.GateNotesArg != "" {
		s.line += " " + g.cfg.GateNotesArg + " " + notes
	}
	// Claude Code reads an Edit rule's leading // as an absolute path. A
	// disallowed Write or Edit would refuse it whatever the rule, so they
	// come off that list: dontAsk refuses any write the rule does not
	// allow, and the reviewer hook refuses any outside the folder.
	args := withoutDenied(slices.Clone(g.cfg.ReviewerArgs), "Write", "Edit")
	// The run's reference repos are read-only folders, as QA gets them: no
	// Edit rule names them, and the reviewer hook refuses writes there.
	s.args = withAllowed(append(readArgs(args, in), "--add-dir", notes), "Edit(/"+notes+"/**)")
	return s, nil
}

// withoutDenied takes tools off an agent's disallowed tools.
func withoutDenied(args []string, tools ...string) []string {
	i := slices.Index(args, "--disallowedTools")
	if i < 0 || i+1 >= len(args) {
		return args
	}
	kept := slices.DeleteFunc(strings.Split(args[i+1], ","), func(t string) bool { return slices.Contains(tools, strings.TrimSpace(t)) })
	if len(kept) == 0 {
		return slices.Delete(args, i, i+2)
	}
	args[i+1] = strings.Join(kept, ",")
	return args
}

// notesNote tells the skill where it may keep notes between its rounds.
func (s skillRun) notesNote() string {
	return "\nYou may keep notes between your rounds on this ticket in " + s.notes +
		". It is kept until the ticket leaves the run, and is the only place you may write.\n"
}

// withAllowed adds tools to an agent's allowed tools, joining the list it
// already has, if any.
func withAllowed(args []string, tools ...string) []string {
	if i := slices.Index(args, "--allowedTools"); i >= 0 && i+1 < len(args) {
		args[i+1] = strings.Join(append([]string{args[i+1]}, tools...), ",")
		return args
	}
	return append(args, "--allowedTools", strings.Join(tools, ","))
}

// pastCap is why a gate stopped at its time cap holds the ticket: the cap,
// and what it was running, on which commit, in which round.
func (g *Gate) pastCap(ctx context.Context, in Input, rr reviewRound, began time.Time) string {
	head, err := git(context.WithoutCancel(ctx), in.Dir, "rev-parse", "--short", "HEAD")
	commit := strings.TrimSpace(head)
	if err != nil || commit == "" {
		commit = "the branch's head"
	}
	return fmt.Sprintf("it ran past its time cap of %v and afm stopped it; it was running /%s on commit %s in round %d, started %s",
		g.gateCap(), strings.TrimSpace(g.cfg.GateSkill), commit, rr.round, began.UTC().Format(time.RFC3339))
}
