package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// resumeBackend reruns every resume, refusing builder patterns other than
// the plan's until they are confirmed, and dismisses inbox items.
type resumeBackend struct {
	*apiBackend
	resumes   []api.ResumeOptions
	dismissed []string
}

func (b *resumeBackend) Resume(_ context.Context, _ api.RunRef, key string, o api.ResumeOptions) (api.ResumeResult, error) {
	b.resumes = append(b.resumes, o)
	if len(o.BuilderAllow) > 0 && !o.ConfirmPatterns {
		return api.ResumeResult{}, fmt.Errorf("the builder patterns would change from Bash(npm *) to %s: %w", strings.Join(o.BuilderAllow, ", "), api.ErrConflict)
	}
	res := api.ResumeResult{Ticket: key, RunID: 7, By: o.By, Note: o.Note, Status: "Todo", Rerun: 9}
	if o.Replan {
		res.Rerun, res.Replan = 0, o.By+" asked for a new plan"
	}
	return res, nil
}

func (b *resumeBackend) Inbox(context.Context, api.RunRef) ([]api.InboxItem, error) {
	return []api.InboxItem{{ID: "7:DEV-1", Kind: "held", Subject: "DEV-1", Text: "held: CI failed"}}, nil
}

func (b *resumeBackend) DismissInbox(_ context.Context, id string, o api.DismissOptions) (api.DismissResult, error) {
	b.dismissed = append(b.dismissed, id+" "+o.Reason)
	return api.DismissResult{ID: id, RunID: 7, Ticket: "DEV-1", By: o.By, Reason: o.Reason}, nil
}

func TestResumeRerunsWithItsChecks(t *testing.T) {
	b := &resumeBackend{apiBackend: &apiBackend{}}
	a, stdout, stderr := apiApp(t, b)
	args := []string{"resume", "DEV-1", "the check is fixed", "--check", "go test ./...", "--check", "make lint"}
	if code := a.Run(context.Background(), args); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if len(b.resumes) != 1 || !slices.Equal(b.resumes[0].Checks, []string{"go test ./...", "make lint"}) || b.resumes[0].Note != "the check is fixed" {
		t.Fatalf("resumes = %+v, want one with both checks and the note", b.resumes)
	}
	if !strings.Contains(stdout.String(), "started run 9") {
		t.Errorf("stdout %q does not name the run started", stdout.String())
	}
}

// A resume changing builder patterns shows the change and asks; only a yes
// resumes, with the patterns confirmed.
func TestResumeAsksBeforeChangingBuilderPatterns(t *testing.T) {
	for _, tc := range []struct {
		answer  string
		resumes int
		want    string
	}{
		{"y\n", 2, "started run 9"},
		{"n\n", 1, "Not resumed."},
	} {
		t.Run(strings.TrimSpace(tc.answer), func(t *testing.T) {
			b := &resumeBackend{apiBackend: &apiBackend{}}
			a, stdout, stderr := apiApp(t, b)
			a.Stdin = strings.NewReader(tc.answer)
			if code := a.Run(context.Background(), []string{"resume", "DEV-1", "--builder-allow", "Bash(docker *)"}); code != exitOK {
				t.Fatalf("exit %d, stderr %q", code, stderr.String())
			}
			if len(b.resumes) != tc.resumes || (tc.resumes == 2 && !b.resumes[1].ConfirmPatterns) {
				t.Fatalf("resumes = %+v, want %d, the last confirming the patterns", b.resumes, tc.resumes)
			}
			if out := stdout.String(); !strings.Contains(out, "Bash(docker *)") || !strings.Contains(out, tc.want) {
				t.Errorf("stdout %q does not show the change and %q", out, tc.want)
			}
		})
	}
}

func TestResumeCanAskForANewPlan(t *testing.T) {
	b := &resumeBackend{apiBackend: &apiBackend{}}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"resume", "--replan", "DEV-1"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if len(b.resumes) != 1 || !b.resumes[0].Replan {
		t.Fatalf("resumes = %+v, want one asking for a new plan", b.resumes)
	}
	if !strings.Contains(stdout.String(), "waits for the next plan") {
		t.Errorf("stdout %q does not say it waits for the next plan", stdout.String())
	}
}

// a resume of a stuck draft says what afm does with it.
func TestResumedTextSaysWhatAfmDoesWithAStuckDraft(t *testing.T) {
	next := "its draft pull request 270 has not moved for 20h0m0s, so afm builds it again on its branch afm/dev-287, toward that pull request"
	for _, res := range []api.ResumeResult{
		{Ticket: "DEV-287", RunID: 155, Status: "Todo", Next: next},
		{Ticket: "DEV-287", RunID: 155, Status: "Todo", Next: next, Rerun: 156},
	} {
		if got := resumedText(res); !strings.Contains(got, next) {
			t.Errorf("resumedText(%+v) = %q, want it to say %q", res, got, next)
		}
	}
}

// a resume says which review finding its note waived, after its
// usual line, and nothing more when it waived nothing.
func TestResumedTextSaysWhatTheNoteWaived(t *testing.T) {
	plain := api.ResumeResult{Ticket: "DEV-1", Status: "Todo"}
	waived := plain
	waived.Waived = "Waived by a person: ci.yml (CI change)."
	if got, want := resumedText(waived), resumedText(plain)+" "+waived.Waived; got != want {
		t.Errorf("resumedText = %q, want %q", got, want)
	}
}

// a resume says which decision it answered, after its usual line.
func TestResumedTextSaysWhichDecisionItAnswered(t *testing.T) {
	plain := api.ResumeResult{Ticket: "DEV-1", Status: "Todo"}
	answered := plain
	answered.Answered = "Answered decision 3 (Keep the retry) as applied with option 1, Drop it."
	if got, want := resumedText(answered), resumedText(plain)+" "+answered.Answered; got != want {
		t.Errorf("resumedText = %q, want %q", got, want)
	}
}

func TestInboxShowsIDsAndDismissesAnItem(t *testing.T) {
	b := &resumeBackend{apiBackend: &apiBackend{}}
	a, stdout, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"inbox"}); code != exitOK || !strings.Contains(stdout.String(), "7:DEV-1") {
		t.Fatalf("afm inbox: exit %d, stdout %q, stderr %q; want the held item's id", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	if code := a.Run(context.Background(), []string{"inbox", "dismiss", "7:DEV-1", "built by hand"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if !slices.Equal(b.dismissed, []string{"7:DEV-1 built by hand"}) || !strings.Contains(stdout.String(), "Dismissed DEV-1") {
		t.Errorf("dismissed %v, stdout %q; want 7:DEV-1 dismissed with the reason", b.dismissed, stdout.String())
	}
	for _, args := range [][]string{{"inbox", "dismiss"}, {"inbox", "dismiss", "7:DEV-1"}, {"inbox", "dismiss", "7:DEV-1", " "}} {
		if code := a.Run(context.Background(), args); code != exitUsage {
			t.Errorf("%v: exit %d, want usage", args, code)
		}
	}
}
