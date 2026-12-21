package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/setup"
)

// setupApp is an App whose setup returns report, keeping the options it
// was called with.
func setupApp(report setup.Report, stdin string) (*App, *SetupOptions, *bytes.Buffer, *bytes.Buffer) {
	var got SetupOptions
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	a := &App{Stdin: strings.NewReader(stdin), Stdout: stdout, Stderr: stderr}
	a.SetupFn = func(_ context.Context, o SetupOptions) (setup.Report, error) {
		got = o
		return report, nil
	}
	return a, &got, stdout, stderr
}

var mixed = setup.Report{Server: "team", Pack: "/packs/team", Items: []setup.Item{
	{Name: "git", State: setup.Done},
	{Name: "Claude Code CLI logged in", State: setup.Missing, Fix: "Run claude and log in."},
	{Name: "Server team in ~/.afm/servers.toml", State: setup.Fixed},
	{Name: "Portal access", State: setup.Todo, Fix: "Ask for portal access."},
}}

func TestSetupPrintsEachItemWithItsFix(t *testing.T) {
	a, got, stdout, _ := setupApp(mixed, "")
	code := a.Run(t.Context(), []string{"setup", "--server", "team", "--pack", "/packs/team"})
	if code != exitFailed {
		t.Errorf("exit %d with an item missing, want %d", code, exitFailed)
	}
	if got.Server != "team" || got.Pack != "/packs/team" || got.Check || got.Confirm == nil {
		t.Errorf("setup called with %+v, want server, pack, no --check and a confirm", got)
	}
	out := stdout.String()
	for _, want := range []string{
		"done     git", "missing  Claude Code CLI logged in", "Run claude and log in.",
		"fixed    Server team", "to-do    Portal access", "Ask for portal access.",
		"1 done, 1 fixed, 1 missing, 1 to-do",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout =\n%s\nwant it to contain %q", out, want)
		}
	}
	if strings.Contains(out, "afm serve --server team and open") {
		t.Errorf("stdout =\n%s\noffers to start a server with an item missing", out)
	}
}

// --check reports and changes nothing: it never offers a fix and never
// offers to start the server, and exits non-zero when anything is missing.
func TestSetupCheckOnlyReports(t *testing.T) {
	a, got, stdout, _ := setupApp(mixed, "y\ny\n")
	if code := a.Run(t.Context(), []string{"setup", "--check", "--server", "team"}); code != exitFailed {
		t.Errorf("exit %d, want %d", code, exitFailed)
	}
	if !got.Check || got.Confirm != nil {
		t.Errorf("setup called with check %v and confirm set %v, want check and no confirm", got.Check, got.Confirm != nil)
	}
	if strings.Contains(stdout.String(), "[y/N]") {
		t.Errorf("stdout =\n%s\nwant no question asked", stdout.String())
	}
	done := setup.Report{Items: []setup.Item{{Name: "git", State: setup.Done}, {Name: "x", State: setup.Todo, Fix: "y"}}}
	a, _, _, _ = setupApp(done, "")
	if code := a.Run(t.Context(), []string{"setup", "--check"}); code != exitOK {
		t.Errorf("exit %d with nothing missing, want %d", code, exitOK)
	}
}

func TestSetupConfirmAsksThePerson(t *testing.T) {
	a, got, stdout, _ := setupApp(mixed, "y\nno\n")
	a.Run(t.Context(), []string{"setup"})
	if !got.Confirm("tool", "brew install tool") {
		t.Error("confirm with y = false, want true")
	}
	if got.Confirm("other", "make other") {
		t.Error("confirm with no = true, want false")
	}
	if got.Confirm("third", "x") {
		t.Error("confirm with no input left = true, want false")
	}
	if !strings.Contains(stdout.String(), "Run brew install tool to set up tool? [y/N] ") {
		t.Errorf("stdout =\n%s\nwant the question", stdout.String())
	}
}

func TestSetupOffersToStartTheServerAndOpenItsUI(t *testing.T) {
	ready := setup.Report{Server: "team", Items: []setup.Item{{Name: "git", State: setup.Done}}}
	a, _, stdout, stderr := setupApp(ready, "y\n")
	var started string
	a.StartFn = func(_ context.Context, server string) error {
		started = server
		return nil
	}
	var ui string
	a.uiFn = func(_ context.Context, server string) int {
		ui = server
		return exitOK
	}
	if code := a.Run(t.Context(), []string{"setup", "--server", "team"}); code != exitOK {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if started != "team" || ui != "team" {
		t.Errorf("started %q and opened the UI of %q, want team for both", started, ui)
	}
	if !strings.Contains(stdout.String(), "Start afm serve --server team and open its UI? [y/N] ") {
		t.Errorf("stdout =\n%s\nwant the offer", stdout.String())
	}
}

func TestSetupDeclinedStartSaysTheCommand(t *testing.T) {
	ready := setup.Report{Server: "team", Items: []setup.Item{{Name: "git", State: setup.Done}}}
	a, _, stdout, _ := setupApp(ready, "n\n")
	a.StartFn = func(context.Context, string) error {
		t.Error("started the server when declined")
		return nil
	}
	if code := a.Run(t.Context(), []string{"setup", "--server", "team"}); code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(stdout.String(), "Start it later with: afm serve --server team") {
		t.Errorf("stdout =\n%s\nwant the command to start it", stdout.String())
	}
}

func TestSetupStartFailureFails(t *testing.T) {
	ready := setup.Report{Server: "team", Items: []setup.Item{{Name: "git", State: setup.Done}}}
	a, _, _, stderr := setupApp(ready, "y\n")
	a.StartFn = func(context.Context, string) error { return errors.New("port taken") }
	if code := a.Run(t.Context(), []string{"setup", "--server", "team"}); code != exitFailed || !strings.Contains(stderr.String(), "port taken") {
		t.Errorf("exit %d, stderr %q; want a failure naming why", code, stderr.String())
	}
}

func TestSetupWithNoServerSaysHowToStartTheDefault(t *testing.T) {
	ready := setup.Report{Pack: "/p", Items: []setup.Item{{Name: "git", State: setup.Done}}}
	a, _, stdout, _ := setupApp(ready, "")
	if code := a.Run(t.Context(), []string{"setup", "--pack", "/p"}); code != exitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(stdout.String(), "Start it with: afm serve --pack /p") {
		t.Errorf("stdout =\n%s\nwant the command for the default server", stdout.String())
	}
}

func TestSetupUsageAndFailures(t *testing.T) {
	a, _, _, _ := setupApp(mixed, "")
	if code := a.Run(t.Context(), []string{"setup", "extra"}); code != exitUsage {
		t.Errorf("exit %d for an argument, want %d", code, exitUsage)
	}
	a.SetupFn = func(context.Context, SetupOptions) (setup.Report, error) {
		return setup.Report{}, errors.New("bad pack")
	}
	stderr := &bytes.Buffer{}
	a.Stderr = stderr
	if code := a.Run(t.Context(), []string{"setup"}); code != exitFailed || !strings.Contains(stderr.String(), "bad pack") {
		t.Errorf("exit %d, stderr %q; want a failure naming why", code, stderr.String())
	}
	a.SetupFn = nil
	if code := a.Run(t.Context(), []string{"setup"}); code != exitFailed {
		t.Errorf("exit %d with no setup, want %d", code, exitFailed)
	}
}
