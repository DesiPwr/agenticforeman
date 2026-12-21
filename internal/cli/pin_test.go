package cli

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// afm resume --on sends the machine to pin the ticket to, and says what the
// pin did; a ticket only pinned, not resumed, says just that.
func TestResumeOnSendsThePinAndSaysWhatItDid(t *testing.T) {
	b := &resumeBackend{apiBackend: &apiBackend{}}
	a, _, stderr := apiApp(t, b)
	if code := a.Run(context.Background(), []string{"resume", "DEV-1", "--on", "ann-mbp"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if len(b.resumes) != 1 || b.resumes[0].On != "ann-mbp" {
		t.Fatalf("resumes = %+v; want one pinning DEV-1 to ann-mbp", b.resumes)
	}
	if got := resumedText(api.ResumeResult{Ticket: "DEV-1", By: "ana", Pinned: "ana unpinned DEV-1: placement chooses its machine again"}); got != "ana unpinned DEV-1: placement chooses its machine again." {
		t.Errorf("text of a pin alone = %q", got)
	}
	got := resumedText(api.ResumeResult{Ticket: "DEV-1", Status: "Todo", Pinned: "ana pinned DEV-1 to ann-mbp"})
	if !strings.Contains(got, "Resumed DEV-1") || !strings.HasSuffix(got, "ana pinned DEV-1 to ann-mbp.") {
		t.Errorf("text of a resume with a pin = %q; want the resume, then the pin", got)
	}
}

// afm run --ticket K --on M pins the tickets it builds; --on without
// --ticket is refused, as it names no ticket to pin.
func TestRunOnPinsItsTickets(t *testing.T) {
	o, err := parseRun("afm run", []string{"--team", "T", "--github-repo", "o/r", "--ticket", "DEV-1", "--on", "ann-mbp"}, io.Discard)
	if err != nil || o.On != "ann-mbp" || len(o.Tickets) != 1 {
		t.Fatalf("parseRun = %+v, %v; want DEV-1 pinned to ann-mbp", o, err)
	}
	if _, err := parseRun("afm run", []string{"--project", "P", "--team", "T", "--github-repo", "o/r", "--on", "ann-mbp"}, io.Discard); err == nil {
		t.Error("--on with no --ticket was taken")
	}
	if err := checkRun(RunOptions{GitHubRepo: "o/r", Poll: 1, On: "ann-mbp", Tickets: []string{"DEV-1"}}, nil, false, true); err == nil {
		t.Error("a kept project with --on was taken")
	}
	if f := runFlagField("on"); f != "On" {
		t.Errorf("runFlagField(on) = %q", f)
	}
}
