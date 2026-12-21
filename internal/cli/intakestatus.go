package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// parseIntakeStatus reads `afm intake status <id> [--follow]`: where the
// intake stands, and which of review's questions are open and who owns
// them. With --follow, review or drafting under way is followed, its
// agents' progress printed, until it ends.
func (a App) parseIntakeStatus(args []string) (apiCall, error) {
	fs := flag.NewFlagSet("afm intake status", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	fs.Usage = func() { fmt.Fprintln(a.Stderr, intakeUsage); fs.PrintDefaults() }
	follow := fs.Bool("follow", false, "follow review or drafting under way until it ends")
	if err := fs.Parse(interspersed(args)); err != nil {
		return nil, errUsage
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return nil, errUsage
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || id <= 0 {
		fmt.Fprintf(a.Stderr, "afm intake status: %q is not an intake id\n", fs.Arg(0))
		return nil, errUsage
	}
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		st, err := c.IntakeStatus(ctx, id)
		if err != nil {
			return err //nolint:wrapcheck // the client's errors name the call
		}
		if err := say(w, "%s", intakeStatusText(st)); err != nil || !*follow || !atWork(st.Stage) {
			return err
		}
		if err := followIntake(ctx, c, st, w); err != nil {
			return err
		}
		if st, err = c.IntakeStatus(ctx, id); err != nil {
			return err //nolint:wrapcheck // as above
		}
		return say(w, "%s", intakeStatusText(st))
	}, nil
}

func atWork(stage string) bool { return stage == api.IntakeReviewing || stage == api.IntakeDrafting }

// intakeEnded carries the end of an intake's work out of WatchIntake.
type intakeEnded struct{ end api.IntakeStageEvent }

func (e intakeEnded) Error() string { return "intake work ended: " + e.end.Stage }

// followIntake prints the events of the intake's work under way, those
// from when its stage started, until it finishes, or fails, which it
// returns as an error.
func followIntake(ctx context.Context, c *api.Client, st api.IntakeStatus, w io.Writer) error {
	var since time.Time
	if st.StartedAt != nil {
		since = *st.StartedAt
	}
	err := c.WatchIntake(ctx, st.ID, 0, func(e api.Event) error {
		if e.At.Before(since) {
			return nil
		}
		if e.Kind != api.EventIntakeStage {
			return say(w, "%s", progressLine(e))
		}
		var s api.IntakeStageEvent
		if err := json.Unmarshal([]byte(e.Body), &s); err != nil {
			return fmt.Errorf("read intake event %d: %w", e.ID, err)
		}
		if s.Stage == api.IntakeFinished || s.Stage == api.IntakeFailed {
			return intakeEnded{s}
		}
		if s.Stage == api.IntakeDrafting {
			return say(w, "Drafting started.\n")
		}
		return nil
	})
	var end intakeEnded
	if !errors.As(err, &end) {
		return err //nolint:wrapcheck // the client's errors name the call
	}
	if end.end.Stage == api.IntakeFailed {
		return fmt.Errorf("intake %d failed: %s", st.ID, end.end.Error)
	}
	return say(w, "Finished.\n")
}

// progressLine is one of an intake agent's events: a line it wrote, or a
// tool it used.
func progressLine(e api.Event) string {
	var ev struct {
		Text string `json:"text"`
		Tool string `json:"tool"`
	}
	_ = json.Unmarshal([]byte(e.Body), &ev)
	at := e.At.Local().Format(time.TimeOnly)
	switch {
	case ev.Tool != "":
		return fmt.Sprintf("%s  %s uses %s\n", at, e.Subject, ev.Tool)
	case strings.TrimSpace(ev.Text) != "":
		return fmt.Sprintf("%s  %s: %s\n", at, e.Subject, strings.TrimSpace(ev.Text))
	}
	return ""
}

// intakeStatusText is the intake's stage in a sentence, then each of
// review's questions: open ones with their owner and how to answer,
// answered ones with who chose what.
func intakeStatusText(st api.IntakeStatus) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Intake %d, %s v%s for %s: ", st.ID, st.Name, st.Version, st.Epic)
	switch st.Stage {
	case api.IntakeReviewing, api.IntakeDrafting:
		fmt.Fprintf(&b, "%s, since %s; follow it with afm intake status %d --follow.\n", st.Stage, startedAt(st), st.ID)
	case api.IntakeFailed:
		fmt.Fprintf(&b, "failed: %s; start it again with %s.\n", st.Error, draftCommand(st.ID, st.Repo))
	case api.IntakeIndexed:
		fmt.Fprintf(&b, "not reviewed yet; review it with %s.\n", draftCommand(st.ID, st.Repo))
	case api.IntakeWaiting:
		fmt.Fprintf(&b, "drafting waits for %d %s.\n", st.Open, plural(st.Open, "answer", "answers"))
	case api.IntakeUncarried:
		n := len(st.Uncarried)
		fmt.Fprintf(&b, "drafted, but it cannot move on while %d %s uncarried: %s; see afm intake show %d --ledger.\n",
			n, plural(n, "clause is", "clauses are"), strings.Join(st.Uncarried, ", "), st.ID)
	case api.IntakeDrafted:
		b.WriteString("drafted, and every clause is carried, nothing to build or deferred.\n")
	default:
		fmt.Fprintf(&b, "every question is answered; draft it with %s.\n", draftCommand(st.ID, st.Repo))
	}
	for _, q := range st.Questions {
		b.WriteString(questionLine(q))
	}
	return b.String()
}

// draftCommand is how to review or draft an intake: in the repo it
// recorded, or, with none, in one to give.
func draftCommand(id int64, repo string) string {
	if repo == "" {
		return fmt.Sprintf("afm intake draft %d --repo <dir>", id)
	}
	return fmt.Sprintf("afm intake draft %d (in %s)", id, repo)
}

// questionLine is one review question, open or answered.
func questionLine(q api.PersonDecision) string {
	var b strings.Builder
	fmt.Fprintf(&b, "  decision %d (%s) %s\n", q.ID, q.Owner, q.Question)
	if len(q.Clauses) > 0 {
		fmt.Fprintf(&b, "    about %s\n", strings.Join(q.Clauses, ", "))
	}
	if q.State != "open" {
		chosen := ""
		if q.Answer >= 1 && q.Answer <= len(q.Options) {
			chosen = ": " + q.Options[q.Answer-1]
		}
		fmt.Fprintf(&b, "    answered by %s%s\n", q.AnsweredBy, chosen)
		return b.String()
	}
	for i, o := range q.Options {
		mark := ""
		if i+1 == q.Recommended {
			mark = " (recommended)"
		}
		fmt.Fprintf(&b, "    %d. %s%s\n", i+1, o, mark)
	}
	if q.TrackerKey != "" {
		fmt.Fprintf(&b, "    also asked in %s\n", trackerRef(q))
	}
	if q.TrackerAnswer != "" {
		fmt.Fprintf(&b, "    %s answered there: %q, which names none of the options; pick the one it means\n", q.TrackerAnswerBy, q.TrackerAnswer)
	}
	fmt.Fprintf(&b, "    open: answer with afm decide %d <option> [note]\n", q.ID)
	return b.String()
}

func startedAt(st api.IntakeStatus) string {
	if st.StartedAt == nil {
		return "an unknown time"
	}
	return st.StartedAt.Local().Format(time.DateTime)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
