package plan

import (
	"strings"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

func TestFormatShowsThePlanAndItsApproval(t *testing.T) {
	t.Parallel()
	p := Derive(sampleSurfaces, append(threeTickets(), Ticket{Key: "BILL-15", Produces: []string{"billing.invoice-api"}, Size: SizeL}), nil)
	p.Hold("BILL-16", "the architect could not classify it")
	run := store.Run{ID: 7, Epic: "Billing", Repo: "o/r"}
	ds := []store.Decision{{Question: "How does BILL-12 relate?", Answer: "billing.invoice-api=produces, size=L", Reason: "it adds the API", Tickets: []string{"BILL-12"}}}

	out := Format(run, p, store.Plan{}, ds)
	for _, want := range []string{
		"Plan for run 7 (Billing): waiting for approval",
		"billing.invoice-api", "services/billing/api/**", "docs/contracts/invoice-api.md",
		"db.migrations", "owner db", "additive",
		"1. BILL-12", "foundation", "produces billing.invoice-api",
		"BILL-13", "consumer", "Waits for the billing.invoice-api contract, which BILL-12 or BILL-15 writes (a contract)",
		"Never builds at the same time as BILL-15: BILL-12 and BILL-15 both change the contract docs/contracts/invoice-api.md of billing.invoice-api, and each relies on it as the other leaves it, so they never build at once (a conflict set)",
		"Conflict sets", "billing.invoice-api: BILL-12, BILL-15",
		"Held for a person", "BILL-16: the architect could not classify it",
		"How does BILL-12 relate?", "billing.invoice-api=produces, size=L", "it adds the API",
		`afm plan --approve --project "Billing" --github-repo o/r`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %q:\n%s", want, out)
		}
	}
	if i, j := strings.Index(out, "1. BILL-12"), strings.Index(out, "BILL-13 "); i > j {
		t.Errorf("BILL-12 is not listed before BILL-13:\n%s", out)
	}

	p.SurfaceMap = ".afm/surfaces/billing.toml"
	for from, want := range map[string]string{
		SurfacesFromFile:      "Surfaces (from the map kept in .afm/surfaces/billing.toml):",
		SurfacesFromArchitect: "Surfaces (proposed by the architect for this plan, kept in .afm/surfaces/billing.toml):",
	} {
		p.SurfacesFrom = from
		if out := Format(run, p, store.Plan{}, nil); !strings.Contains(out, want) {
			t.Errorf("plan with surfaces from %q lacks %q:\n%s", from, want, out)
		}
	}

	approved := Format(run, p, store.Plan{ApprovedBy: "naresh", ApprovedAt: time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)}, nil)
	if !strings.Contains(approved, "approved by naresh at 2026-11-26 09:00 UTC") || strings.Contains(approved, "--approve") {
		t.Errorf("approved plan:\n%s", approved)
	}
	run.State = store.RunRunning
	building := Format(run, p, store.Plan{ApprovedBy: "naresh", ApprovedAt: time.Date(2026, 11, 26, 9, 0, 0, 0, time.UTC)}, nil)
	if !strings.Contains(building, "approved by naresh at 2026-11-26 09:00 UTC, building") {
		t.Errorf("plan a run is building:\n%s", building)
	}
}

// A person approves the builder's added commands with the plan.
func TestFormatShowsTheBuildersAddedPatterns(t *testing.T) {
	t.Parallel()
	run := store.Run{ID: 7, Epic: "Billing", Repo: "o/r", BuilderAllow: "Bash(npm *)\nBash(npx *)"}
	out := Format(run, Plan{}, store.Plan{}, nil)
	if !strings.Contains(out, "Builders may also run: Bash(npm *), Bash(npx *)") {
		t.Errorf("plan lacks the builder's patterns:\n%s", out)
	}
	if out := Format(store.Run{ID: 7, Epic: "Billing"}, Plan{}, store.Plan{}, nil); strings.Contains(out, "may also run") {
		t.Errorf("plan with no added patterns names some:\n%s", out)
	}
}

// A risky added pattern is marked with its reason, and a safe one is not.
func TestFormatMarksRiskyBuilderPatterns(t *testing.T) {
	t.Parallel()
	run := store.Run{ID: 7, Epic: "Billing", Repo: "o/r", BuilderAllow: "Bash(npm ci)\nBash(curl *)"}
	out := Format(run, Plan{}, store.Plan{}, nil)
	if !strings.Contains(out, "  Risky: Bash(curl *) can download code from anywhere with curl, for the builder to run\n") {
		t.Errorf("plan does not mark Bash(curl *):\n%s", out)
	}
	if strings.Contains(out, "Risky: Bash(npm ci)") {
		t.Errorf("plan marks the safe Bash(npm ci):\n%s", out)
	}
}

func TestFormatConsumerOfASurfaceNoTicketProduces(t *testing.T) {
	t.Parallel()
	p := Derive([]Surface{{Name: "store.api", Paths: []string{"internal/store/**"}}}, []Ticket{
		{Key: "DEV-73", Consumes: []string{"store.api"}},
	}, nil)
	out := Format(store.Run{ID: 1, Epic: "E"}, p, store.Plan{}, nil)
	line := out[strings.Index(out, "1. DEV-73"):]
	line = line[:strings.Index(line, "\n")]
	if !strings.Contains(line, "ready") || !strings.Contains(line, "builds against store.api as it is on the base branch") ||
		strings.Contains(strings.ToLower(line), "waits for") {
		t.Errorf("DEV-73's line = %q, want ready, building against store.api as it is on the base branch", line)
	}
}

func TestFormatShowsTheNamesAndWhereEachCameFrom(t *testing.T) {
	t.Parallel()
	p := Derive(nil, []Ticket{{Key: "XY-12", Title: "fix(unlock): Unlock keeps badge"}}, nil)
	p.Naming = &Naming{
		Branch: NameRule{Template: "{type}/{KEY}-{slug}", From: "CLAUDE.md", Quote: "Branches: `{type}/{KEY}-{slug}`"},
		Title:  NameRule{Template: "{type}({scope}): {KEY} {summary}", From: FromPack},
		Commit: NameRule{From: FromAfm},
		Note:   "the architect could not read them",
	}
	nameTickets(&p)
	out := Format(store.Run{ID: 1, Epic: "E"}, p, store.Plan{}, nil)
	for _, want := range []string{
		"Names (approved with the plan):",
		"branch:    {type}/{KEY}-{slug}, from CLAUDE.md: \"Branches: `{type}/{KEY}-{slug}`\"",
		"pr title:  {type}({scope}): {KEY} {summary}, from the pack",
		"commit:    afm's default (any subject)",
		"the architect could not read them",
		"XY-12: branch fix/XY-12-unlock-keeps-badge, title \"fix(unlock): XY-12 Unlock keeps badge\"",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %q:\n%s", want, out)
		}
	}
	if out := Format(store.Run{ID: 1, Epic: "E"}, Plan{}, store.Plan{}, nil); strings.Contains(out, "Names") {
		t.Errorf("a plan saved with no names shows some:\n%s", out)
	}
}

// A person sees which repo each ticket of a multi-repo plan is built in,
// and why, before approving it.
func TestFormatShowsEachTicketsRepoAndWhy(t *testing.T) {
	t.Parallel()
	p := Derive(nil, []Ticket{
		{Key: "XY-3770", Title: "Enrich fleets", Repo: "o/core-services", RepoWhy: "names convoy/internal/modules/enrichorder, which only o/core-services has"},
		{Key: "XY-4120", Title: "Load fleets", Repo: "o/etl-jobs", RepoWhy: "its Repo: line"},
	}, nil)
	out := Format(store.Run{ID: 3, Epic: "Fleet", Repo: "o/core-services"}, p, store.Plan{}, nil)
	for _, want := range []string{
		"Repos (approved with the plan):",
		"XY-3770: o/core-services (names convoy/internal/modules/enrichorder, which only o/core-services has)",
		"XY-4120: o/etl-jobs (its Repo: line)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %q:\n%s", want, out)
		}
	}
	// A plan of one repo says nothing new.
	one := Format(store.Run{ID: 4, Epic: "Fleet", Repo: "o/r"}, Derive(nil, []Ticket{{Key: "A-1", Repo: "o/r", RepoWhy: repoWhyOnly}}, nil), store.Plan{}, nil)
	if strings.Contains(one, "Repos (") {
		t.Errorf("plan of one repo shows repos:\n%s", one)
	}
}

func TestFormatEmptyPlan(t *testing.T) {
	t.Parallel()
	out := Format(store.Run{ID: 1, Epic: "E"}, Plan{}, store.Plan{}, nil)
	for _, want := range []string{"Surfaces: none", "Tickets: none"} {
		if !strings.Contains(out, want) {
			t.Errorf("empty plan lacks %q:\n%s", want, out)
		}
	}
}
