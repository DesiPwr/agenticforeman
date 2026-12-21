package app

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// logLines is a log sink that several goroutines may write.
type logLines struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logLines) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(b) //nolint:wrapcheck // a buffer's write does not fail
}

func (l *logLines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// The run's own repo's builders were started without the pack's
// builder_tools, as the options the scheduler was built from never took
// the pack's, so a builder (first turn, resumed session, CI fix) was
// refused them as not granted. A run that starts, and the same run
// continued after a stop, logs the tools its builders and gate reviewers
// may call, read from the flags each is given.
func TestARunsBuildersAndGateGetThePacksToolsWhenItStartsAndContinues(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p, err := pack.Load(filePack(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	p.Build.BuilderTools = []string{"mcp__stage__query"}
	p.Review.GateSkill, p.Review.GateTools = "branch-review", []string{"mcp__stage__explain"}
	path := filepath.Join(t.TempDir(), "afm.db")
	st := seededStore(t, path)
	r, err := st.CreateRun(ctx, store.Run{Epic: "P", StartedBy: "n", State: store.RunPlanned, Repo: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	savePlan(t, st, r)
	if err := st.ApprovePlan(ctx, r.ID, "n"); err != nil {
		t.Fatal(err)
	}
	o := cli.RunOptions{Project: "P", Team: "T", GitHubRepo: "o/r", Repo: gitRepo(t, "o/r", "origin"), Store: path, Base: "main",
		Remote: "origin", Worktrees: filepath.Join(t.TempDir(), "wt"), Version: "v0.1.0", TimeCap: time.Hour, UsageMax: 0.9, Checks: []string{"make test"}, ReviewRounds: 2, Builders: 1,
		CheckTimeout: time.Minute, Poll: time.Second, ReadyState: "Todo", InProgressState: "In Progress", ReviewState: "In Review", DoneState: "Done"}
	for _, tc := range []struct {
		name string
		o    func() cli.RunOptions
		msg  string
	}{
		{"start", func() cli.RunOptions { return o }, "the run starts"},
		{"continue", func() cli.RunOptions {
			if err := st.SetRunState(ctx, r.ID, store.RunStopped); err != nil {
				t.Fatal(err)
			}
			c := o
			c.Continue = r.ID
			return c
		}, "the run continues"},
	} {
		var out logLines
		log := slog.New(slog.NewTextHandler(&out, nil))
		if _, _, err := prepareLogged(ctx, tc.o(), p, noEnv, t.TempDir(), namePool(nil), nil, nil, nil, log); err != nil {
			t.Fatalf("%s: prepare: %v", tc.name, err)
		}
		line := toolsLine(out.String())
		if !strings.Contains(line, tc.msg) {
			t.Errorf("%s: logged %q, want a line saying %q", tc.name, line, tc.msg)
		}
		if !strings.Contains(line, "builder_tools=mcp__stage__query") || !strings.Contains(line, "gate_tools=mcp__stage__explain") {
			t.Errorf("%s: logged %q, want the builder and gate tools named", tc.name, line)
		}
	}
}

// The review gate of the run's own repo and of every lane gives its
// reviewer the pack's gate_tools and its fix rounds the builder_tools.
func TestEveryGateGivesItsReviewerThePacksGateTools(t *testing.T) {
	t.Parallel()
	var p pack.Pack
	p.Build.BuilderTools = []string{"mcp__stage__query"}
	p.Review.GateSkill, p.Review.GateTools = "branch-review", []string{"mcp__stage__explain"}
	o := withPackGate(withDeny(cli.RunOptions{Checks: []string{"make test"}}, p), p)
	for name, ro := range map[string]cli.RunOptions{"own repo": o, "lane": withRunSettings(o, cli.RunOptions{})} {
		cfg := gateConfig(ro, nil, nil, 0, nil)
		if got := grantedTools(cfg.ReviewerArgs, p.Review.GateTools); len(got) != 1 {
			t.Errorf("%s reviewer args = %q, want the pack's gate tool", name, cfg.ReviewerArgs)
		}
		if got := grantedTools(cfg.BuilderArgs, p.Build.BuilderTools); len(got) != 1 {
			t.Errorf("%s fix-round args = %q, want the pack's builder tool", name, cfg.BuilderArgs)
		}
	}
}

// toolsLine is the line of logs that names the run's agents' tools.
func toolsLine(logs string) string {
	for l := range strings.Lines(logs) {
		if strings.Contains(l, "builder_tools=") {
			return l
		}
	}
	return ""
}

// The tools logged are those the flags actually allow: a pack tool the
// flags do not name is not one an agent may call.
func TestGrantedToolsAreTheOnesTheFlagsAllow(t *testing.T) {
	t.Parallel()
	args := builderArgs([]string{"Bash(npm *)"}, []string{"mcp__pg__query"}, nil)
	if got := grantedTools(args, []string{"mcp__pg__query", "mcp__gone__query"}); strings.Join(got, ",") != "mcp__pg__query" {
		t.Errorf("granted builder tools = %q, want mcp__pg__query only", got)
	}
	rev := reviewerArgs("", []string{"mcp__pg__explain"}, false)
	if got := grantedTools(rev, []string{"mcp__pg__explain"}); len(got) != 0 {
		t.Errorf("granted gate tools with no gate skill = %q, want none", got)
	}
	rev = reviewerArgs("review", []string{"mcp__pg__explain"}, false)
	if got := grantedTools(rev, []string{"mcp__pg__explain"}); strings.Join(got, ",") != "mcp__pg__explain" {
		t.Errorf("granted gate tools = %q, want mcp__pg__explain", got)
	}
}
