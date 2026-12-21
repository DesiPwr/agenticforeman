package app

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// feedSize is how many of a run's latest steps an epic's card shows.
const feedSize = 6

// activityIn is what an epic's Now and Next are made from: its stage as
// the page shows it, the epic, what it needs of the person, what its runs
// did when none is going, and when its stage began (since, zero when not
// known). readError is how the last read of its PRD failed, at readAt,
// with the next read at retryAt; planAt is when its last plan failed.
// build is its run building, or whose tickets wait to merge.
type activityIn struct {
	stage   string
	epic    api.Epic
	needs   api.NeedsMe
	outcome string
	since   time.Time

	readError       string
	readAt, retryAt time.Time
	planAt          time.Time
	build           *buildNow
	loc             *time.Location
}

// buildNow is the run an epic builds with and its tickets, and its wait on
// a tracker whose reads fail, nil when it waits on none.
type buildNow struct {
	run         store.Run
	tickets     []store.Ticket
	trackerWait *api.TrackerWait
}

// nowNext is what afm does on an epic now and what comes next, and the
// error it hit, if any. It reads only what in holds, so each stage's lines
// are tested apart from the store.
func nowNext(in activityIn) api.Activity {
	a := stageLines(in)
	a.Problem = problem(in)
	return a
}

func afmLine(agent, text string, since *time.Time) api.ActivityLine {
	return api.ActivityLine{Who: api.WhoAFM, Agent: agent, Text: text, Since: since}
}

func youLine(text string, since *time.Time, link *api.NeedItem) api.ActivityLine {
	return api.ActivityLine{Who: api.WhoYou, Text: text, Since: since, Link: link}
}

// stamp is t as a line's since, nil when zero.
func stamp(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

var epicLink = &api.NeedItem{Kind: api.LinkEpic, Text: "the epic's page"}

// stageLines are the Now and Next lines of in's stage.
func stageLines(in activityIn) api.Activity {
	e := in.epic
	since := stamp(in.since)
	if a, ok := stoppedLines(in); ok {
		return a
	}
	switch in.stage {
	case api.EpicReading:
		return api.Activity{Now: afmLine("", "afm is reading the PRD", since), Next: afmLine("reviewer", "afm's reviewer reviews it", nil)}
	case api.EpicReviewing:
		return api.Activity{Now: afmLine("reviewer", "afm's reviewer is reviewing the PRD"+docVersion(e.Latest), e.StartedAt),
			Next: afmLine("drafter", "afm's drafter drafts the tickets, or asks you first", nil)}
	case api.EpicWaiting:
		return waitingLines(in, since)
	case api.EpicDrafting:
		return api.Activity{Now: afmLine("drafter", "afm's drafter is drafting the tickets", e.StartedAt),
			Next: youLine("you approve the drafts on the epic's page", nil, nil)}
	case api.EpicDraftsReady:
		n := needCount(in.needs, api.NeedApprove)
		return api.Activity{Now: youLine(fmt.Sprintf("%d %s for your approval", n, plural(n, "draft or change waits", "drafts and changes wait")),
			since, firstNeed(in.needs, api.NeedApprove)), Next: afmLine("", "afm creates the tickets in the tracker", nil)}
	case api.EpicTicketsCreated:
		return api.Activity{Now: afmLine("", "no ticket was created: every draft was dropped", nil),
			Next: afmLine("", "afm reads each new version of the PRD", nil)}
	case api.EpicReadyToBuild:
		n := len(e.ToBuild)
		return api.Activity{Now: youLine(fmt.Sprintf("%d %s ready to build: choose the build options and make the plan", n,
			plural(n, "ticket is", "tickets are")), nil, epicLink),
			Next: afmLine("architect", "afm's architect plans the build, then you approve the plan", nil)}
	case api.EpicPlanning:
		what := "the build"
		if n := len(e.ToBuild); n > 0 {
			what = fmt.Sprintf("%d %s", n, plural(n, "ticket", "tickets"))
		}
		return api.Activity{Now: afmLine("architect", "afm's architect is planning "+what, since),
			Next: youLine("you approve the plan here", nil, nil)}
	case api.EpicPlanWaiting:
		return planWaitingLines(in, since)
	case api.EpicPlanFailed:
		return api.Activity{Now: youLine("the plan failed: make it again on the epic's page", nil, epicLink),
			Next: afmLine("architect", "afm's architect plans the build again", nil)}
	case api.EpicBuilding:
		return buildingLines(in)
	case api.EpicBuilt:
		return api.Activity{Now: afmLine("", fmt.Sprintf("every ticket is built (%d of %d)", e.Built, e.Created), nil),
			Next: afmLine("", "nothing: afm stops following the PRD", nil)}
	case api.EpicNoRun:
		return api.Activity{Now: afmLine("", "no run of it is going: "+in.outcome, nil), Next: needsNext(in.needs, "nothing waits on you")}
	case api.EpicFailed:
		return failedLines(in)
	}
	return api.Activity{Now: afmLine("", in.stage, since), Next: needsNext(in.needs, "nothing waits on you")}
}

// stoppedLines say the epic's run is stopped and what comes next: continue
// it, or, when it cannot be continued, build the epic again, which plans
// its tickets not done in a new run. ok is false unless the epic's latest
// run is stopped and nothing else of it goes on; a stopped run that can be
// continued leaves tickets ready to build to their own lines.
func stoppedLines(in activityIn) (api.Activity, bool) {
	e := in.epic
	if e.BuildRun == 0 || e.BuildRunState != store.RunStopped || e.Planning {
		return api.Activity{}, false
	}
	freed := slices.Contains(e.FreedRuns, e.BuildRun)
	switch in.stage {
	case api.EpicBuilding, api.EpicNoRun:
	case api.EpicReadyToBuild:
		if !freed {
			return api.Activity{}, false
		}
	default:
		return api.Activity{}, false
	}
	if !freed {
		next := fmt.Sprintf("you continue it: afm run --continue %d, or Continue on its page", e.BuildRun)
		if n := in.needs.Count; n > 0 {
			next += fmt.Sprintf(" (%d other %s on you)", n, plural(n, "thing waits", "things wait"))
		}
		return api.Activity{Now: afmLine("", fmt.Sprintf("run %d is stopped: afm builds none of its tickets", e.BuildRun), nil),
			Next: youLine(next, nil, nil)}, true
	}
	now := fmt.Sprintf("run %d is stopped and cannot be continued (%s)", e.BuildRun, notContinuedWhy)
	n := len(e.ToBuild)
	if n == 0 {
		return api.Activity{Now: afmLine("", now+": none of its tickets is left to build", nil),
			Next: needsNext(in.needs, "nothing waits on you")}, true
	}
	return api.Activity{Now: afmLine("", fmt.Sprintf("%s: %d %s ready to build again", now, n, plural(n, "ticket is", "tickets are")), nil),
		Next: youLine("you build the epic again on its page: afm's architect plans a new run, which takes up the stopped run's open pull requests",
			nil, epicLink)}, true
}

func docVersion(v string) string {
	if v == "" {
		return ""
	}
	return " v" + v
}

// waitingLines are review's questions waiting for the person, or, every
// one answered, drafting waiting for them to start it.
func waitingLines(in activityIn, since *time.Time) api.Activity {
	if n := in.epic.Open; n > 0 {
		return api.Activity{Now: youLine(fmt.Sprintf("%d %s from review %s for your answer", n, plural(n, "question", "questions"), plural(n, "waits", "wait")),
			since, firstNeed(in.needs, api.NeedQuestion)), Next: afmLine("drafter", "afm's drafter drafts the tickets once you answer", nil)}
	}
	return api.Activity{Now: youLine("every question is answered: start drafting on the epic's page", since, epicLink),
		Next: afmLine("drafter", "afm's drafter drafts the tickets", nil)}
}

func planWaitingLines(in activityIn, since *time.Time) api.Activity {
	text, link := "the plan waits for your approval", epicLink
	if p := firstNeed(in.needs, api.NeedPlan); p != nil {
		text, link = fmt.Sprintf("run %d's plan waits for your approval", p.Run), p
	}
	return api.Activity{Now: youLine(text, since, link), Next: afmLine("builder", "afm builds the tickets once you approve", nil)}
}

func failedLines(in activityIn) api.Activity {
	if in.readError != "" {
		return api.Activity{Now: afmLine("", "afm could not read the PRD and waits to try again", stamp(in.readAt)),
			Next: afmLine("", "afm reads the PRD again", nil)}
	}
	return api.Activity{Now: youLine("afm's work on the PRD failed: start it again on the epic's page", in.epic.StartedAt, epicLink),
		Next: afmLine("reviewer", "afm's reviewer reviews the PRD again", nil)}
}

// buildingLines say what the run's tickets do: building, waiting and why,
// or, none left to build, the pull requests waiting for the person.
func buildingLines(in activityIn) api.Activity {
	var tickets []store.Ticket
	var since *time.Time
	if in.build != nil {
		tickets, since = in.build.tickets, stamp(in.build.run.StartedAt)
	}
	c := countTickets(tickets)
	if in.build != nil && in.build.trackerWait != nil {
		// The run rides out a failing tracker; what it builds
		// goes on, but no ticket starts until the tracker answers.
		return api.Activity{Now: afmLine("", fmt.Sprintf("run %d waits on the tracker, whose reads fail: no ticket starts until it answers; %s",
			in.build.run.ID, c.say()), stamp(in.build.trackerWait.Since)),
			Next: needsNext(in.needs, "afm reads the tracker again, then goes on building")}
	}
	merges := needCount(in.needs, api.NeedMerge)
	if len(c.building) == 0 && len(c.waiting) == 0 && merges > 0 {
		return api.Activity{Now: youLine(fmt.Sprintf("%d %s ready to merge", merges, plural(merges, "pull request is", "pull requests are")),
			nil, firstNeed(in.needs, api.NeedMerge)),
			Next: afmLine("", plural(merges, "afm marks the ticket done once it merges", "afm marks each ticket done once it merges"), nil)}
	}
	return api.Activity{Now: afmLine("builder", c.say(), since),
		Next: needsNext(in.needs, "afm opens a pull request for each ticket, for you to merge")}
}

// ticketCount is a run's tickets by what they do.
type ticketCount struct {
	building, waiting              []string
	toMerge, merged, held, stalled int
}

func countTickets(ts []store.Ticket) ticketCount {
	var c ticketCount
	for _, t := range ts {
		switch t.State {
		case scheduler.StateBuilding:
			c.building = append(c.building, t.Key)
		case scheduler.StateQueued, scheduler.StateResumed:
			c.waiting = append(c.waiting, t.Key+": "+queuedWhy(t))
		case scheduler.StateReview:
			c.toMerge++
		case scheduler.StateDone:
			c.merged++
		case scheduler.StateHeld:
			c.held++
		case scheduler.StateStalled, scheduler.StateInterrupted:
			c.stalled++
		}
	}
	return c
}

func queuedWhy(t store.Ticket) string {
	if t.Waits != "" {
		return t.Waits
	}
	return "for a free builder"
}

// say is the counts as one line, the tickets building and waiting named.
func (c ticketCount) say() string {
	var parts []string
	if n := len(c.building); n > 0 {
		parts = append(parts, fmt.Sprintf("afm's builders are building %d %s (%s)", n, plural(n, "ticket", "tickets"), strings.Join(c.building, ", ")))
	} else {
		parts = append(parts, "afm is building no ticket now")
	}
	if n := len(c.waiting); n > 0 {
		parts = append(parts, fmt.Sprintf("%d %s (%s)", n, plural(n, "waits", "wait"), strings.Join(c.waiting, "; ")))
	}
	for _, p := range []struct {
		n    int
		what string
	}{{c.toMerge, plural(c.toMerge, "waits", "wait") + " to merge"}, {c.held, "held"}, {c.stalled, "stalled"}, {c.merged, "merged"}} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", p.n, p.what))
		}
	}
	return strings.Join(parts, "; ")
}

// needsNext is the person's next turn when something waits on them, linked
// to the first thing; else otherwise, afm's.
func needsNext(n api.NeedsMe, otherwise string) api.ActivityLine {
	if len(n.Items) == 0 {
		return afmLine("", otherwise, nil)
	}
	first := n.Items[0]
	return youLine(fmt.Sprintf("you: %s (%d %s on you)", needSay(first), n.Count, plural(n.Count, "thing waits", "things wait")), nil, &first)
}

// needSay is what a needs-me item asks, as its link on the page reads.
func needSay(it api.NeedItem) string {
	switch it.Kind {
	case api.NeedQuestion:
		return "Answer: " + it.Text
	case api.NeedApprove:
		return "Approve: " + it.Text
	case api.NeedPlan:
		return "Approve the plan: " + it.Text
	case api.NeedMerge:
		return fmt.Sprintf("Merge %s: %s", it.Ticket, it.Text)
	case api.NeedReview:
		return fmt.Sprintf("Review %s: %s", it.Ticket, it.Text)
	case api.NeedHeld:
		return fmt.Sprintf("Held %s: %s", it.Ticket, it.Text)
	case api.NeedQA:
		return "QA sent back " + it.Ticket
	}
	return it.Text
}

func firstNeed(n api.NeedsMe, kind string) *api.NeedItem {
	i := slices.IndexFunc(n.Items, func(it api.NeedItem) bool { return it.Kind == kind })
	if i < 0 {
		return nil
	}
	it := n.Items[i]
	return &it
}

func needCount(n api.NeedsMe, kind string) int {
	c := 0
	for _, it := range n.Items {
		if it.Kind == kind {
			c += it.Count
		}
	}
	return c
}

// problem is the error afm hit for the epic, first a failed read of its
// PRD, then its work on the PRD failing, its plan failing and a ticket
// stalling; nil when there is none.
func problem(in activityIn) *api.ActivityProblem {
	switch {
	case in.readError != "":
		loc := in.loc
		if loc == nil {
			loc = time.Local
		}
		return &api.ActivityProblem{Text: "afm could not read the PRD: " + in.readError, At: stamp(in.readAt),
			Then: "afm reads it again at " + in.retryAt.In(loc).Format("15:04"), RetryAt: stamp(in.retryAt)}
	case in.stage == api.EpicFailed && in.epic.Error != "":
		return &api.ActivityProblem{Text: "afm's work on the PRD failed: " + in.epic.Error, At: in.epic.StartedAt,
			Then: "afm waits for you: start it again on the epic's page"}
	case in.stage == api.EpicPlanFailed && in.epic.BuildError != "":
		return &api.ActivityProblem{Text: "the plan failed: " + in.epic.BuildError, At: stamp(in.planAt),
			Then: "afm waits for you: make the plan again on the epic's page"}
	}
	if in.build == nil {
		return nil
	}
	if w := in.build.trackerWait; w != nil {
		return trackerProblem(in.build.run.ID, w)
	}
	for _, t := range in.build.tickets {
		if t.State != scheduler.StateStalled {
			continue
		}
		text := t.Key + " stalled"
		if t.Waits != "" {
			text += ": " + t.Waits
		}
		return &api.ActivityProblem{Text: text, At: stamp(t.UpdatedAt), Then: "afm waits for you: resume or drop it on its page"}
	}
	return nil
}

// feed is the latest steps of r across tickets, newest first, at most
// feedSize, each as the ticket's timeline says it.
func feed(r store.Run, tickets []store.Ticket, evs []store.Event) []api.FeedStep {
	known := map[string]bool{}
	for _, t := range tickets {
		known[t.Key] = true
	}
	built := map[string]bool{}
	var out []api.FeedStep
	for _, e := range evs {
		b := readBody(e.Body)
		key := ticketOf(e, b)
		if !known[key] {
			continue
		}
		s, ok := describe(e, b, built[key])
		built[key] = built[key] || e.Kind == eventAgentSession
		if !ok {
			continue
		}
		who := actorOf(eventInfo{kind: e.Kind, subject: e.Subject, ticket: key, rawBody: e.Body, body: b})
		out = append(out, api.FeedStep{Run: r.ID, Ticket: key, Agent: actorName(who), Text: s.Title, At: e.CreatedAt})
	}
	slices.Reverse(out)
	return out[:min(len(out), feedSize)]
}

// ticketOf is the ticket an event is about: its body's, else its subject,
// a builder's session naming its ticket after the role.
func ticketOf(e store.Event, b eventBody) string {
	if b.Ticket != "" {
		return b.Ticket
	}
	if k, ok := strings.CutPrefix(e.Subject, "builder-"); ok {
		return k
	}
	return e.Subject
}

// actorName says who did a step in a word or two.
func actorName(a api.Actor) string {
	switch a.Kind {
	case api.ActorAgent:
		if a.Role != "" {
			return a.Role
		}
		return a.Name
	case api.ActorPerson:
		if a.Name != "" {
			return a.Name
		}
		return "a person"
	}
	return "afm"
}
