package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// afm worker has every subcommand the worker parts fill; those not built
// yet say which part builds them, without needing a server. Join, list,
// approve, decline, set, remove and link, connect and the machines' side
// of link, and timings are built; timings calls the conductor's API like
// the operator's other subcommands.
func TestWorkerSubcommandsSayWhichPartBuildsThem(t *testing.T) {
	t.Parallel()
	want := map[string]string{
		"join": "workers-1", "list": "workers-1", "approve": "workers-1", "decline": "workers-1",
		"set": "workers-1", "remove": "workers-1", "link": "workers-1", "connect": "workers-5", "timings": "workers-6",
		"figures": "workers-4",
	}
	if len(workerCommands) != len(want) {
		t.Errorf("%d worker subcommands; want %d", len(workerCommands), len(want))
	}
	for _, c := range workerCommands {
		if want[c.Name] != c.Part {
			t.Errorf("afm worker %s names part %s; want %s", c.Name, c.Part, want[c.Name])
		}
	}
	var stdout, stderr bytes.Buffer
	app := App{Stdout: &stdout, Stderr: &stderr}
	code := app.Run(context.Background(), []string{"worker", "timings", "ann-mbp"})
	if code != exitFailed {
		t.Errorf("exit = %d; want %d", code, exitFailed)
	}
	if got := stderr.String(); strings.Contains(got, "not built yet") || !strings.Contains(got, "no API to call") {
		t.Errorf("stderr = %q; want afm worker timings built, asking for the conductor's API", got)
	}
	if api.WorkerParts["workers-6"] == "" {
		t.Error("workers-6 is not one of the parts")
	}
}

func TestWorkerUsage(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		args []string
		code int
		out  string
	}{
		{[]string{"worker"}, exitUsage, "Usage: afm worker <subcommand>"},
		{[]string{"worker", "fly"}, exitUsage, `unknown subcommand "fly"`},
		{[]string{"worker", "-h"}, exitOK, "timings"},
		{[]string{"worker", "join"}, exitUsage, "afm worker join <link>"},
		{[]string{"worker", "join", "https://example.com"}, exitUsage, "not an afm join link"},
		{[]string{"worker", "approve"}, exitUsage, "name the machine first"},
		{[]string{"worker", "link", "--new", "--off"}, exitUsage, "usage: afm worker link"},
		{[]string{"worker", "list", "x"}, exitUsage, "takes no arguments"},
	} {
		var stdout, stderr bytes.Buffer
		code := App{Stdout: &stdout, Stderr: &stderr}.Run(context.Background(), c.args)
		if code != c.code || !strings.Contains(stdout.String()+stderr.String(), c.out) {
			t.Errorf("%v: exit %d, out %q%q; want %d and %q", c.args, code, stdout.String(), stderr.String(), c.code, c.out)
		}
	}
	var stdout bytes.Buffer
	App{Stdout: &stdout, Stderr: &bytes.Buffer{}}.Run(context.Background(), []string{"help"})
	if !strings.Contains(stdout.String(), "worker ") {
		t.Error("afm help does not list afm worker")
	}
}
