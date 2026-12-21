package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/naming"
	"github.com/DesiPwr/agenticforeman/internal/plan"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

func TestMakePlanTakesTheNamesFromCLAUDEmdThenThePack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openAppStore(t)
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "CLAUDE.md"), []byte("Branches are `{type}/{KEY}-{slug}`.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tr := &fakeLister{set: tracker.ReadySet{Ready: []tracker.Ticket{{Key: "BILL-12", Title: "fix(api): Invoice API"}}}}
	names := `{"branch": {"template": "{type}/{KEY}-{slug}", "file": "CLAUDE.md", "quote": "Branches are"}, "pr_title": {"template": ""}, "commit": {"template": ""}, "reason": "r"}`
	rt := &scriptedRunner{replies: []string{apiSurfaceReply, relReply("produces"), names}}
	var out bytes.Buffer
	from := planNames{pack: naming.Shapes{Title: "{KEY} {summary}"}, home: t.TempDir()}
	_, p, err := makePlan(ctx, st, planOpts(t, repo), from, tr, rt, &out)
	if err != nil {
		t.Fatalf("makePlan: %v", err)
	}
	if e, _ := p.Ticket("BILL-12"); e.Branch != "fix/BILL-12-invoice-api" || e.PRTitle != "BILL-12 Invoice API" {
		t.Errorf("BILL-12 = %+v, want the branch from CLAUDE.md and the title from the pack", e)
	}
	for _, want := range []string{`from CLAUDE.md: "Branches are"`, "from the pack", `BILL-12: branch fix/BILL-12-invoice-api, title "BILL-12 Invoice API"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("plan lacks %q:\n%s", want, out.String())
		}
	}
}

func TestARunAppliesTheApprovedNames(t *testing.T) {
	t.Parallel()
	pack := naming.Shapes{Branch: "pack/{KEY}", Commit: "{KEY}: {summary}"}
	approved := plan.Naming{Branch: plan.NameRule{Template: "{type}/{KEY}-{slug}", From: "CLAUDE.md"}, Commit: plan.NameRule{From: plan.FromAfm}}
	if got, want := runShapes(plan.Plan{Naming: &approved}, pack), (naming.Shapes{Branch: "{type}/{KEY}-{slug}"}); got != want {
		t.Errorf("shapes = %+v, want the approved plan's %+v", got, want)
	}
	// A plan saved before names were recorded keeps the pack's.
	if got := runShapes(plan.Plan{}, pack); got != pack {
		t.Errorf("shapes = %+v, want the pack's", got)
	}
}

func TestThePlanViewShowsTheNamesAndEachTicketsBranchAndTitle(t *testing.T) {
	t.Parallel()
	p := plan.Derive(nil, []plan.Ticket{{Key: "XY-12", Title: "Keep it"}}, nil)
	p.Tickets[0].Branch, p.Tickets[0].PRTitle = "feat/XY-12-keep-it", "feat: XY-12 Keep it"
	p.Naming = &plan.Naming{Branch: plan.NameRule{Template: "{type}/{KEY}-{slug}", From: "CLAUDE.md", Quote: "Branches"},
		Title: plan.NameRule{Template: "{type}: {KEY} {summary}", From: plan.FromPack}, Commit: plan.NameRule{From: plan.FromAfm}}
	v := planView(p, nil)
	if tk := v.Tickets[0]; tk.Branch != "feat/XY-12-keep-it" || tk.PRTitle != "feat: XY-12 Keep it" {
		t.Errorf("ticket = %+v", tk)
	}
	n := v.Naming
	if n == nil || n.Branch.Quote != "Branches" || n.Branch.From != "CLAUDE.md" || n.Title.From != plan.FromPack || n.Commit.Template != "" {
		t.Errorf("naming = %+v", n)
	}
	if planView(plan.Plan{}, nil).Naming != nil {
		t.Error("a plan saved with no names shows some")
	}
}

func TestPushChecksRunInTurnAndStopAtTheFirstRefusal(t *testing.T) {
	t.Parallel()
	var ran []string
	check := func(name string, err error) func(context.Context, string, string, string) error {
		return func(context.Context, string, string, string) error {
			ran = append(ran, name)
			return err
		}
	}
	refused := errors.New("refused")
	err := pushChecks(check("surfaces", nil), check("commits", refused), check("never", nil))(context.Background(), "K-1", "/d", "b")
	if !errors.Is(err, refused) || strings.Join(ran, ",") != "surfaces,commits" {
		t.Errorf("err = %v after %v", err, ran)
	}
}
