package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/github"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// TicketTimeline is a ticket's steps from planning to merge, oldest first,
// built from the run's events about it as the web ticket page builds them.
func (b *backend) TicketTimeline(ctx context.Context, ref api.RunRef, key string) ([]api.TimelineStep, error) {
	r, t, err := b.ticket(ctx, ref, key)
	if err != nil {
		return nil, err
	}
	evs, err := b.st.ListEvents(ctx, r.ID, 0)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	return timeline(r, t, evs, time.Now()), nil
}

func timeline(r store.Run, t store.Ticket, evs []store.Event, now time.Time) []api.TimelineStep {
	var steps []api.TimelineStep
	var ciEvents []store.Event
	if !r.StartedAt.IsZero() {
		steps = append(steps, api.TimelineStep{At: r.StartedAt, Kind: "planned", Title: fmt.Sprintf("Run %d started", r.ID),
			Detail: r.Epic + " from its approved plan.", Actor: afmActor})
	}
	built := false
	for _, e := range evs {
		b := readBody(e.Body)
		if e.Subject != t.Key && b.Ticket != t.Key {
			continue
		}
		if e.Subject == t.Key && slices.Contains(scheduler.CIEventKinds, e.Kind) {
			ciEvents = append(ciEvents, e)
		}
		s, ok := describe(e, b, built)
		if !ok {
			continue
		}
		built = built || e.Kind == eventAgentSession
		s.At = e.CreatedAt
		s.Actor = actorOf(eventInfo{kind: e.Kind, subject: e.Subject, ticket: t.Key, rawBody: e.Body, body: b})
		steps = append(steps, s)
	}
	if t.PR != 0 && !t.PROpenedAt.IsZero() {
		steps = append(steps, api.TimelineStep{At: t.PROpenedAt, Kind: "pr", Title: fmt.Sprintf("Pull request #%d opened", t.PR),
			Detail: prDetail(t), Actor: afmActor})
	}
	// A stable sort keeps steps of the same moment in the order recorded.
	slices.SortStableFunc(steps, func(a, b api.TimelineStep) int { return a.At.Compare(b.At) })
	stillWaiting(steps, scheduler.CIWaiting(ciEvents, now))
	return steps
}

// stillWaiting puts how long the pull request has waited with no check on
// its last waiting step, while it still waits.
func stillWaiting(steps []api.TimelineStep, waiting string) {
	if waiting == "" {
		return
	}
	for i := len(steps) - 1; i >= 0; i-- {
		if steps[i].Kind == "ci_wait" {
			steps[i].Detail = waiting
			return
		}
	}
}

const eventAgentSession = "agent_session"

// eventBody holds the fields of every event body the timeline reads. A
// body that is a sentence, such as a merge's, reads as empty.
type eventBody struct {
	Ticket     string     `json:"ticket"`
	By         string     `json:"by"`
	Agent      string     `json:"agent"`
	Surface    string     `json:"surface"`
	Change     string     `json:"change"`
	Reason     string     `json:"reason"`
	ToVersion  int        `json:"to_version"`
	Args       reportArgs `json:"args"`
	Round      int        `json:"round"`
	Attempt    int        `json:"attempt"`
	Findings   []finding  `json:"findings"`
	Marker     string     `json:"marker"`
	Incomplete string     `json:"incomplete"`
	Skipped    string     `json:"skipped"`
	// AllowedSkips are the skipped items a person's earlier decision
	// allowed (review.Recorded); Allowed is a CI event's, not these.
	AllowedSkips []review.AllowedSkip `json:"allowed_skips"`
	Checks       []string             `json:"checks"`
	Why          map[string]string    `json:"why"`
	Head         string               `json:"head"`
	Base         string               `json:"base"`
	Merge        int                  `json:"merge"`
	Conflicts    []string             `json:"conflicts"`
	Files        []string             `json:"files"`
	Reviewed     bool                 `json:"reviewed"`
	Decision     string               `json:"decision"`
	Note         string               `json:"note"`
	Waits        string               `json:"waits"`
	Waived       string               `json:"waived"`
	Wait         string               `json:"wait"`
	Session      string               `json:"session"`
	FromRun      int64                `json:"from_run"`
	ToRun        int64                `json:"to_run"`
	PR           int                  `json:"pr"`
	Commit       string               `json:"commit"`
	Was          string               `json:"was"`
	Step         string               `json:"step"`
	Title        string               `json:"title"`
	Detail       string               `json:"detail"`
	DecisionID   int64                `json:"decision_id"`
	Status       string               `json:"status"`
	Comments     []bounceComment      `json:"comments"`
	Question     string               `json:"question"`
	Answer       string               `json:"answer"`
	QuestionID   int64                `json:"question_id"`
	MessageID    int64                `json:"message_id"`
	NoChecks     bool                 `json:"no_checks"`
	Allowed      bool                 `json:"allowed"`
	Applied      bool                 `json:"applied"`
	Running      string               `json:"running"`
	Stopped      bool                 `json:"stopped"`
}

type reportArgs struct {
	Status  string `json:"status"`
	Summary string `json:"summary"`
}

type finding struct {
	Severity string `json:"severity"`
	Summary  string `json:"summary"`
}

func readBody(s string) eventBody {
	var b eventBody
	// A field of another type is skipped and the rest still read.
	_ = json.Unmarshal([]byte(s), &b)
	return b
}

func step(kind, title, detail string) api.TimelineStep {
	return api.TimelineStep{Kind: kind, Title: title, Detail: detail}
}

// describe is the step one event adds, or false for events the timeline
// leaves out, such as each tool an agent calls.
func describe(e store.Event, b eventBody, built bool) (api.TimelineStep, bool) {
	if s, ok := planStep(e, b, built); ok {
		return s, true
	}
	if s, ok := ciStep(e, b); ok {
		return s, true
	}
	if s, ok := questionStep(e, b); ok {
		return s, true
	}
	if s, ok := workerStep(e); ok {
		return s, true
	}
	if s, ok := reuseStep(e); ok {
		return s, true
	}
	return holdStep(e, b)
}

// questionStep is a builder's question to the architect, or how it was
// settled. They are build steps: the timeline's kinds stay as they are.
func questionStep(e store.Event, b eventBody) (api.TimelineStep, bool) {
	switch e.Kind {
	case hub.EventBuilderQuestion:
		return step("build", "Asked the architect", b.Question), true
	case hub.EventQuestionAnswered:
		return step("build", "The architect answered", b.Answer), true
	case hub.EventQuestionPassed:
		return step("build", "Passed to a person", cmp.Or(b.Answer, fmt.Sprintf("passed to the person as decision %d", b.DecisionID))), true
	case hub.EventQuestionRaised:
		return step("build", "Raised to a person", fmt.Sprintf("The question %s, so afm raised it to the person.", b.Answer)), true
	case EventOperatorAnswered:
		return step("build", fmt.Sprintf("Question %d answered", b.QuestionID),
			fmt.Sprintf("%s asked: %s Answered in message %d: %s", b.Agent, b.Question, b.MessageID, b.Answer)), true
	case plan.EventFoundationSplit:
		// The plan was approved with a foundation split out.
		return step("planned", "Foundation split out at approval", b.Detail), true
	case plan.EventFoundationDeclined:
		return step("planned", "Foundation declined at approval", b.Detail), true
	case scheduler.EventRequestJudged:
		// How the architect judged a ticket request.
		if b.Applied {
			return step("planned", "Ticket request applied without a person", fmt.Sprintf("afm applied decision %d itself: %s.", b.DecisionID, b.Reason)), true
		}
		return step("planned", "Ticket request put to a person", fmt.Sprintf("A person decides decision %d: %s", b.DecisionID, b.Reason)), true
	}
	return api.TimelineStep{}, false
}

// planStep is a lease, contract, build, QA or review step.
func planStep(e store.Event, b eventBody, built bool) (api.TimelineStep, bool) {
	switch e.Kind {
	case store.EventLeaseGranted:
		detail := "Granted by " + cmp.Or(b.By, "its owner") + "."
		switch b.By {
		case "plan":
			detail = "Granted by the plan."
		case "publish":
			detail = "Granted before a push that changes files in it, outside the ticket's plan."
		}
		return step("lease", "Lease on "+e.Subject, detail), true
	case eventAgentSession:
		if built || !strings.HasPrefix(e.Subject, "builder-") {
			return api.TimelineStep{}, false
		}
		return step("build", "Build started", e.Subject+" started work in its own worktree."), true
	case hub.EventContractChangeRequested:
		return step("contract", "Contract change asked", fmt.Sprintf("%s: %s, because %s.", b.Surface, b.Change, b.Reason)), true
	case hub.EventContractChangeAccepted:
		return step("contract", "Contract change accepted", fmt.Sprintf("%s moves to version %d: %s.", b.Surface, b.ToVersion, b.Reason)), true
	case hub.EventContractChangeRefused:
		return step("contract", "Contract change refused", fmt.Sprintf("%s: %s.", b.Surface, b.Reason)), true
	case hub.EventContractPaused:
		return step("contract", "Paused for a contract change", fmt.Sprintf("%s is moving to version %d.", b.Surface, b.ToVersion)), true
	case hub.EventReport:
		return step("build", "Builder reported "+cmp.Or(b.Args.Status, "in"), b.Args.Summary), true
	case review.EventQAFindings:
		return gateStep("qa", "QA", b), true
	case review.EventReviewFindings:
		return gateStep("review", "Review", b), true
	case github.EventApproved:
		return step("review", "Approved", e.Body), true
	case github.EventChangesRequested:
		return step("review", "Changes requested", e.Body), true
	}
	return api.TimelineStep{}, false
}

// gateStep is a QA or review round: passed, or what goes back to the builder,
// with the pack's review gate's marker when its skill ran the review. A gate
// review that could not run what it needed is incomplete, never passed.
// What it left out under the pack's gate_may_skip is shown either way.
func gateStep(kind, who string, b eventBody) api.TimelineStep {
	said := ""
	if b.Marker != "" {
		said = " The review gate said " + b.Marker + "."
	}
	said = allowedSkips(b.AllowedSkips) + said
	if pack := packSkipped(b.Skipped, b.AllowedSkips); pack != "" {
		said = " Not run, as the pack allows: " + pack + "." + said
	}
	if b.Incomplete != "" {
		return step(kind, who+" incomplete", fmt.Sprintf("Round %d: the review gate could not run: %s. %s%s", b.Round, b.Incomplete,
			incompleteNext(b.Findings), said))
	}
	var open []string
	for _, f := range b.Findings {
		if f.Severity == "must-fix" {
			open = append(open, f.Summary)
		}
	}
	if len(open) > 0 {
		return step(kind, fmt.Sprintf("%s found %d to fix", who, len(open)),
			fmt.Sprintf("Round %d: %s. Back to the builder.%s", b.Round, strings.Join(open, "; "), said))
	}
	kept := ""
	if len(b.Findings) > 0 {
		kept = fmt.Sprintf("; %d left for the pull request", len(b.Findings))
	}
	return step(kind, who+" passed", fmt.Sprintf("Round %d: nothing must be fixed%s.%s", b.Round, kept, said))
}

// allowedSkips names, for each not-run item a person's earlier decision let
// the gate skip, that decision and the earlier round's wording it matched,
// as the gate words a check differently each round.
func allowedSkips(as []review.AllowedSkip) string {
	var b strings.Builder
	for _, a := range as {
		fmt.Fprintf(&b, " Not run, as decision %d allowed for an earlier round's %q: %s.", a.Decision, a.Earlier, a.Item)
	}
	return b.String()
}

// packSkipped is skipped, the round's skipped items joined by "; ", less
// those an earlier decision allowed: the rest the pack allows.
func packSkipped(skipped string, as []review.AllowedSkip) string {
	// Bracketed by separators, an item matches only itself, not one it
	// begins or ends.
	rest := "; " + skipped + "; "
	for _, a := range as {
		rest = strings.Replace(rest, "; "+a.Item+"; ", "; ", 1)
	}
	return strings.TrimSuffix(strings.TrimPrefix(rest, "; "), "; ")
}

// incompleteNext is what follows an incomplete review: its must-fix
// findings go back to the builder, and with none the operator holds it.
func incompleteNext(fs []finding) string {
	var open []string
	for _, f := range fs {
		if f.Severity == "must-fix" {
			open = append(open, f.Summary)
		}
	}
	if len(open) == 0 {
		return "Held for the operator."
	}
	return strings.Join(open, "; ") + ": back to the builder."
}

// ciStep is a step of the pull request's checks, a base merge or the merge.
func ciStep(e store.Event, b eventBody) (api.TimelineStep, bool) {
	switch e.Kind {
	case scheduler.EventCIPending:
		// Only a head with no check yet: a running check is no news.
		return step("ci_wait", "Waiting for CI", scheduler.CINoChecksWaiting+onHead(b)+"."), b.NoChecks
	case scheduler.EventCIFailed:
		return step("pr", "CI failed", checksOf(b)+" failed"+onHead(b)+"."), true
	case scheduler.EventCIRerun:
		return step("ci_rerun", rerunTitle(b), checksOf(b)+onHead(b)+" rerun: "+cmp.Or(whyOf(b), "it may be flaky")+"."), true
	case EventBaseRerun:
		// afm re-running a red base by itself, and how that went.
		return step("ci_rerun", "afm's re-run of "+b.Base, b.Detail), true
	case scheduler.EventCIRetitle:
		return step("ci_rerun", "Retitled", checksOf(b)+" refused the pull request's title, so afm retitled it "+
			strconv.Quote(b.Title)+" and ran the check again."), true
	case scheduler.EventCIFixRound:
		return step("ci_fix", fmt.Sprintf("Fix round %d", b.Round),
			fmt.Sprintf("The builder fixes %s on %s: %s.", checksOf(b), b.Head, cmp.Or(whyOf(b), "it failed"))), true
	case scheduler.EventCIPassed:
		return step("pr", "CI passed", "Every required check passed."), true
	case scheduler.EventStoppedForMerge:
		// afm merge --stop-running, as the run carried it out.
		if !b.Stopped {
			return step("ci_fix", "Nothing to stop for the merge", fmt.Sprintf("%s asked to stop its %s to merge it, which had ended by then.", b.By, b.Running)), true
		}
		return step("ci_fix", "Stopped for the merge", fmt.Sprintf("%s merged it with afm merge --stop-running, so afm stopped its %s.", b.By, b.Running)), true
	case scheduler.EventEndedOnMerge:
		return step("ci_fix", "Ended on the merge", e.Body+"."), true
	case github.EventClosed:
		return step("pr", "Pull request closed", e.Body), true
	case scheduler.EventBaseMerged:
		return step("base_merge", "Base merged", baseMerged(b)), true
	case scheduler.EventBaseNotMerged:
		return step("base_not_merged", "Base not merged", fmt.Sprintf("Base %s not merged: %s.", b.Base, b.Reason)), true
	case EventOperatorMerged, github.EventMerged:
		return step("merged", "Merged", e.Body), true
	case EventMergeNoticed:
		return step("merged", "Merged outside afm", mergeNoticedDetail(b)), true
	}
	return api.TimelineStep{}, false
}

// holdStep is a ticket stalling, waiting, held for a person or resumed.
func holdStep(e store.Event, b eventBody) (api.TimelineStep, bool) {
	switch e.Kind {
	case scheduler.EventCIStalled:
		return step("stalled", "CI stalled", checksOf(b)+" still failed after the fix rounds."), true
	case scheduler.EventCIHeld:
		if b.Reason != "" {
			return step("held", "CI held", b.Reason), true
		}
		return step("held", "CI held", checksOf(b)+" kept failing for infrastructure reasons after afm's reruns: "+whyOf(b)+"."), true
	case scheduler.EventCINone:
		if b.Allowed {
			return step("pr", "No CI", b.Reason+". CI counts as passed: the pack or project allows a repo without CI."), true
		}
		return step("held", "No CI", b.Reason+". Held: the pack or project does not allow a repo without CI."), true
	case scheduler.EventStalled:
		return step("stalled", "Stalled", b.Reason), true
	case scheduler.EventStallRetry:
		return step("resumed", "A new builder starts", b.Decision), true
	case scheduler.EventStallHeld:
		return step("held", "Held for a person", cmp.Or(b.Reason, b.Decision)), true
	case scheduler.EventCapacityWaiting:
		return step("waiting", "Waiting for capacity", b.Reason), true
	case scheduler.EventMergeWaiting:
		return step("held", "Waiting for a merge", b.Wait), true
	case scheduler.EventBlockerMerged:
		// Its tracker said not done; GitHub had it merged.
		return step("planned", "Blocker merged on GitHub", e.Body), true
	case EventResumeAsked:
		return step("resumed", "Resumed by "+cmp.Or(b.By, "a person"), resumeAskedDetail(b)), true
	case scheduler.EventResumed:
		return resumedStep(b), true
	case EventQABounced:
		return step("resumed", "Sent back by QA", bouncedDetail(b)), true
	case EventReworkAsked:
		return step("resumed", "Sent back by "+cmp.Or(b.By, "a person"), "Note for the builder: "+b.Note), true
	case scheduler.EventReworkRefused:
		return step("held", "Not sent back", "afm did not send it back: "+b.Reason+"."), true
	case EventHeldSuperseded:
		return step("held", "Superseded", "It left the inbox: "+b.Reason+"."), true
	case EventHeldDismissed:
		return step("held", "Dismissed from the inbox", cmp.Or(b.By, "A person")+" dismissed it: "+b.Reason+"."), true
	case scheduler.EventDecisionApplied:
		return appliedStep(b)
	case checkoutput.EventWaited:
		return waitStep(e)
	}
	return api.TimelineStep{}, false
}

// appliedSteps are each step of applying a person's decision, as a kind the
// timeline contract already has and a title.
var appliedSteps = map[string][2]string{
	scheduler.StepCriteria: {"planned", "Criteria rewritten for decision %d"},
	scheduler.StepKept:     {"planned", "Not sent back for decision %d"},
	scheduler.StepSentBack: {"resumed", "Sent back to building for decision %d"},
	scheduler.StepContract: {"contract", "Next contract version for decision %d"},
	scheduler.StepLease:    {"lease", "Lease to extend a contract for decision %d"},
	scheduler.StepResumed:  {"resumed", "Resumed for decision %d"},
	// The answer went to the builder still running.
	scheduler.StepDelivered: {"resumed", "Answer to decision %d delivered to the running builder"},
	scheduler.StepOrdered:   {"planned", "Ordered by a blocks link for decision %d"},
	// Its blocks link could not be written; a person adds it.
	scheduler.StepOrderFailed: {"held", "Blocks link not written for decision %d"},
	// Held until another ticket merges; afm resumes it then.
	scheduler.StepWaitsMerge: {"planned", "Held until another ticket merges for decision %d"},
	// Its follow-up needs a repo the run does not hold.
	scheduler.StepOtherRepo: {"planned", "Follow-up for another repo, from decision %d"},
	// A review finding the answer waived; later reviews do not raise it
	// as must-fix.
	scheduler.StepWaived: {"planned", "Review finding waived by a person for decision %d"},
	// It asked to waive a finding, and none open was named.
	scheduler.StepNotWaived: {"planned", "No review finding waived for decision %d"},
	// Its answer parks it, which only holds in the run that filed it.
	scheduler.StepNotParked: {"planned", "Not parked by decision %d, filed in an earlier run"},
}

// appliedStep is one step of applying a person's decision, naming who
// decided.
func appliedStep(b eventBody) (api.TimelineStep, bool) {
	s, ok := appliedSteps[b.Step]
	if !ok {
		return api.TimelineStep{}, false
	}
	return step(s[0], fmt.Sprintf(s[1], b.DecisionID), fmt.Sprintf("Decided by %s. %s", cmp.Or(b.By, "a person"), b.Detail)), true
}

// rerunTitle names a rerun, with which one on its head when afm counts
// them.
func rerunTitle(b eventBody) string {
	if b.Attempt > 0 {
		return fmt.Sprintf("Rerun %d", b.Attempt)
	}
	return "Rerun"
}

func checksOf(b eventBody) string {
	return cmp.Or(strings.Join(b.Checks, ", "), "a check")
}

func onHead(b eventBody) string {
	if b.Head == "" {
		return ""
	}
	return " on " + b.Head
}

// whyOf is why afm gave each check what it did, as one phrase.
func whyOf(b eventBody) string {
	var why []string
	for _, c := range b.Checks {
		if w := b.Why[c]; w != "" {
			why = append(why, w)
		}
	}
	return strings.Join(why, "; ")
}

func baseMerged(b eventBody) string {
	what := ""
	switch {
	case len(b.Conflicts) > 0:
		what = ", with conflicts in " + strings.Join(b.Conflicts, ", ")
	case len(b.Files) > 0:
		what = ", changing " + strings.Join(b.Files, ", ")
	}
	reviewed := ""
	if b.Reviewed {
		reviewed = "; reviewed"
	}
	why := ""
	if b.Reason != "" {
		why = ": " + b.Reason
	}
	return fmt.Sprintf("Merge %d brought in %s%s%s%s.", b.Merge, b.Base, what, reviewed, why)
}

func mergeNoticedDetail(b eventBody) string {
	by, as := "", ""
	if b.By != "" {
		by = " by " + b.By
	}
	if b.Commit != "" {
		as = " as " + b.Commit
	}
	return fmt.Sprintf("Pull request #%d merged%s%s while the ticket was %s; afm marked it done.", b.PR, by, as, b.Was)
}

// resumeAskedDetail is a person's resume of a held ticket: their note and
// why afm held it.
func resumeAskedDetail(b eventBody) string {
	out := "No note."
	if b.Note != "" {
		out = "Note for the builder: " + b.Note + "."
	}
	if b.Reason != "" {
		out += " Held because " + b.Reason + "."
	}
	if b.Waits != "" {
		out += " Resumed while " + b.Waits + "."
	}
	if b.Waived != "" {
		out += " " + b.Waived
	}
	return out
}

// bouncedDetail is a tester sending a done ticket back: which pull request,
// and what they said since the merge.
func bouncedDetail(b eventBody) string {
	out := fmt.Sprintf("%s moved it to %s after pull request #%d merged (round %d); afm put it back in the queue%s.",
		cmp.Or(b.By, "QA"), cmp.Or(b.Status, "QA failed"), b.PR, b.Round, bouncedWhere(b.ToRun, b.Waits))
	if len(b.Comments) == 0 {
		return out + " The tester left no comments."
	}
	return out + " Their comments: " + bounceNote(b.Comments)
}

// bouncedWhere says which run builds a bounced ticket again, or that the
// next run does and why; empty for a bounce from before afm said.
func bouncedWhere(toRun int64, waits string) string {
	switch {
	case toRun != 0:
		return fmt.Sprintf(", and run %d builds it again", toRun)
	case waits != "":
		return ", for the next afm run, since " + waits
	}
	return ""
}

// resumedStep is a run taking a resume: the held builder's session going
// on, or a new builder from the kept work.
func resumedStep(b eventBody) api.TimelineStep {
	if b.Round > 0 {
		return bounceTakenStep(b)
	}
	by := cmp.Or(b.By, "a person")
	if b.Session != "" {
		note := "on " + by + "'s resume, with no note."
		if b.Note != "" {
			note = "with " + by + "'s note: " + b.Note + "."
		}
		return step("resumed", "Builder resumed", "Its session goes on "+note)
	}
	note := " No note."
	if b.Note != "" {
		note = " Note: " + b.Note + "."
	}
	return step("resumed", "A new builder starts", fmt.Sprintf("From the kept work of run %d, with %s's resume.%s", b.FromRun, by, note))
}

// bounceTakenStep is a run taking a ticket QA sent back: its builder's
// session going on, or a new builder from the merged code.
func bounceTakenStep(b eventBody) api.TimelineStep {
	said := " The tester left no comments."
	if b.Note != "" {
		said = " Their comments: " + b.Note
	}
	detail := fmt.Sprintf("%s sent pull request #%d back; a new branch from the base.%s", cmp.Or(b.By, "QA"), b.PR, said)
	if b.Session != "" {
		return step("resumed", fmt.Sprintf("Builder resumed for QA round %d", b.Round), detail)
	}
	return step("resumed", fmt.Sprintf("A new builder starts for QA round %d", b.Round), detail)
}

func prDetail(t store.Ticket) string {
	if t.StartedAt.IsZero() || t.PROpenedAt.Before(t.StartedAt) {
		return "Opened by the builder's branch."
	}
	return duration(t.PROpenedAt.Sub(t.StartedAt)) + " after the build started."
}

// duration is d as the ticket page writes it: minutes, or hours and minutes.
func duration(d time.Duration) string {
	m := int(d.Round(time.Minute).Minutes())
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%dh %dm", m/60, m%60)
}
