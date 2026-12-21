package plan

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/toolallow"
)

// Format is a plan as afm plan --show prints it: the surface map, the
// tickets in build order, conflict sets, held tickets and the architect's
// decisions, so a person sees what they approve and why.
func Format(run store.Run, p Plan, saved store.Plan, decisions []store.Decision) string {
	var b strings.Builder
	status := "waiting for approval"
	if saved.Approved() {
		status = fmt.Sprintf("approved by %s at %s", saved.ApprovedBy, saved.ApprovedAt.UTC().Format("2006-01-02 15:04 MST"))
	}
	if run.State == store.RunRunning {
		status += ", building"
	}
	fmt.Fprintf(&b, "Plan for run %d (%s): %s\n", run.ID, run.Epic, status)
	formatBuilderAllow(&b, run.BuilderAllow)
	formatBases(&b, run.Repo, p)
	if len(p.Picked) > 0 {
		fmt.Fprintf(&b, "Picked tickets: %s\n", strings.Join(p.Picked, ", "))
	}
	formatSurfaces(&b, p)
	formatTickets(&b, p)
	formatRepos(&b, p)
	formatSplits(&b, p)
	formatNames(&b, p)
	if len(p.ConflictSets) > 0 {
		b.WriteString("\nConflict sets (never built at the same time):\n")
		for _, cs := range p.ConflictSets {
			fmt.Fprintf(&b, "  %s: %s\n", cs.Shown(), strings.Join(cs.Tickets, ", "))
		}
	}
	b.WriteString(OverlapsText(p))
	b.WriteString(ContractReleasesText(p))
	if cycles := p.ContractCycles(); len(cycles) > 0 {
		b.WriteString("\nContract cycles (afm starts the ticket named in each first; split one ticket of each before building to avoid the wait):\n")
		for _, c := range cycles {
			fmt.Fprintf(&b, "  %s\n", c)
		}
	}
	formatHeld(&b, "Held for a person", p.HeldTickets)
	formatHeld(&b, "Left out", p.LeftOut)
	formatCIQuotes(&b, p)
	formatLocalOnly(&b, p)
	if len(decisions) > 0 {
		b.WriteString("\nArchitect's decisions:\n")
		for i, d := range decisions {
			fmt.Fprintf(&b, "  %d. %s\n     %s (%s)\n", i+1, d.Question, d.Answer, d.Reason)
		}
	}
	if !saved.Approved() {
		fmt.Fprintf(&b, "\nApprove it with: afm plan --approve --project %q --github-repo %s\n", run.Epic, run.Repo)
	}
	return b.String()
}

// formatBases shows the base branch each repo builds on, approved with the
// plan; a plan saved before bases were recorded shows none.
func formatBases(b *strings.Builder, repo string, p Plan) {
	if p.Base != "" {
		fmt.Fprintf(b, "Base: %s %s\n", cmp.Or(repo, "the run's repo"), p.Base)
	}
	for _, r := range slices.Sorted(maps.Keys(p.RepoBases)) {
		fmt.Fprintf(b, "Base: %s %s\n", r, p.RepoBases[r])
	}
}

// formatHeld lists tickets not planned under title, each with why; none
// shows nothing.
func formatHeld(b *strings.Builder, title string, held []HeldTicket) {
	if len(held) == 0 {
		return
	}
	fmt.Fprintf(b, "\n%s:\n", title)
	for _, h := range held {
		fmt.Fprintf(b, "  %s: %s\n", h.Key, h.Reason)
	}
}

// formatCIQuotes lists criteria asking the builder to quote a CI run, so a
// person rewords them before approving: CI runs only on the pull request,
// which afm opens after QA passes.
func formatCIQuotes(b *strings.Builder, p Plan) {
	var lines []string
	for _, key := range p.Order {
		if e, ok := p.Ticket(key); ok {
			for _, c := range e.CIQuotes {
				lines = append(lines, fmt.Sprintf("  %s: %s\n", e.Key, c))
			}
		}
	}
	if len(lines) == 0 {
		return
	}
	b.WriteString("\nCriteria to reword (they ask the builder to quote a CI run, which exists only once afm opens the pull request; " +
		"say what CI must show instead, and afm checks it at the CI step):\n")
	b.WriteString(strings.Join(lines, ""))
}

// formatBuilderAllow shows the builder's added commands, approved with the
// plan, marking each risky one with why.
func formatBuilderAllow(b *strings.Builder, allow string) {
	if allow == "" {
		return
	}
	fmt.Fprintf(b, "Builders may also run: %s\n", strings.ReplaceAll(allow, "\n", ", "))
	for _, p := range strings.Split(allow, "\n") {
		if why := toolallow.Risk(p); why != "" {
			fmt.Fprintf(b, "  Risky: %s %s\n", p, why)
		}
	}
}

// surfacesOrigin says where the surface map came from: a map kept for these
// tickets, named, or one proposed for this plan. Plans saved before maps
// were kept per epic name no file.
func surfacesOrigin(from, path string) string {
	if path == "" {
		path = ".afm/surfaces.toml"
	}
	switch from {
	case SurfacesFromFile:
		return "from the map kept in " + path
	case SurfacesFromArchitect:
		return "proposed by the architect for this plan, kept in " + path
	}
	return path
}

func formatSurfaces(b *strings.Builder, p Plan) {
	if len(p.Surfaces) == 0 {
		fmt.Fprintf(b, "\nSurfaces: none (%s)\n", surfacesOrigin(p.SurfacesFrom, p.SurfaceMap))
		return
	}
	fmt.Fprintf(b, "\nSurfaces (%s):\n", surfacesOrigin(p.SurfacesFrom, p.SurfaceMap))
	for _, s := range p.Surfaces {
		var extra []string
		if s.Contract != "" {
			extra = append(extra, "contract "+s.Contract)
		}
		if s.Owner != "" {
			extra = append(extra, "owner "+s.Owner)
		}
		if s.Additive {
			extra = append(extra, "additive")
		}
		if s.IsDocs() {
			extra = append(extra, "docs")
		}
		fmt.Fprintf(b, "  %s: %s", p.ShowSurface(s), strings.Join(s.Paths, ", "))
		if len(extra) > 0 {
			fmt.Fprintf(b, " (%s)", strings.Join(extra, ", "))
		}
		b.WriteString("\n")
	}
}

func formatTickets(b *strings.Builder, p Plan) {
	if len(p.Order) == 0 {
		b.WriteString("\nTickets: none\n")
		return
	}
	b.WriteString("\nTickets in build order:\n")
	tw := tabwriter.NewWriter(b, 0, 0, 2, ' ', 0)
	for i, key := range p.Order {
		e, _ := p.Ticket(key)
		state := "ready"
		if !e.Ready() {
			state = "waiting"
		}
		fmt.Fprintf(tw, "  %d. %s\t%s\t%s\t%s\t%s\n", i+1, e.Key, e.Role, sizeOr(e.Size), state, ticketDetail(e, p.Waits(key)))
	}
	_ = tw.Flush() // writes to a strings.Builder, which cannot fail
}

// formatRepos shows, in a plan of several repos, the repo each ticket is
// built in and why, so a person approves that too. A plan of one repo
// shows nothing.
func formatRepos(b *strings.Builder, p Plan) {
	if len(p.Repos) < 2 && !p.MultiRepo() {
		return
	}
	b.WriteString("\nRepos (approved with the plan):\n")
	for _, key := range p.Order {
		e, ok := p.Ticket(key)
		if !ok {
			continue
		}
		fmt.Fprintf(b, "  %s: %s", e.Key, cmp.Or(e.Repo, "-"))
		if e.RepoWhy != "" {
			fmt.Fprintf(b, " (%s)", e.RepoWhy)
		}
		b.WriteString("\n")
	}
}

// formatSplits shows each ticket the architect split into one ticket per
// repo, with its parts and contract, so a person approves the split too.
func formatSplits(b *strings.Builder, p Plan) {
	if len(p.Splits) == 0 {
		return
	}
	b.WriteString("\nSplits (approved with the plan):\n")
	for _, s := range p.Splits {
		fmt.Fprintf(b, "  %s\n", s.Shown())
	}
}

// formatNames shows the naming shapes with where each came from, quoting
// CLAUDE.md, and the branch and title each ticket gets, so a person
// approves them with the plan. Plans saved before names were recorded show
// none.
func formatNames(b *strings.Builder, p Plan) {
	n := p.Naming
	if n == nil {
		return
	}
	b.WriteString("\nNames (approved with the plan):\n")
	for _, r := range []struct {
		label, none string
		rule        NameRule
	}{
		{"branch:  ", "afm/<key>-<slug>", n.Branch},
		{"pr title:", "<title> (<KEY>)", n.Title},
		{"commit:  ", "any subject", n.Commit},
	} {
		fmt.Fprintf(b, "  %s  %s\n", r.label, ruleText(r.rule, r.none))
	}
	if n.Note != "" {
		fmt.Fprintf(b, "  (%s)\n", n.Note)
	}
	for _, key := range p.Order {
		if e, ok := p.Ticket(key); ok && e.Branch != "" {
			fmt.Fprintf(b, "  %s: branch %s, title %q\n", e.Key, e.Branch, e.PRTitle)
		}
	}
}

func ruleText(r NameRule, none string) string {
	switch r.From {
	case FromAfm, "":
		return "afm's default (" + none + ")"
	case FromPack:
		return r.Template + ", from the pack"
	}
	return fmt.Sprintf("%s, from %s: %q", r.Template, r.From, r.Quote)
}

func sizeOr(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// ticketDetail is a ticket's line after its state: its title, the surfaces
// it produces and consumes, and waits, each thing it waits for as the plan
// page says it.
func ticketDetail(e Entry, waits []string) string {
	var parts []string
	if len(e.Produces) > 0 {
		parts = append(parts, "produces "+strings.Join(e.Produces, ", "))
	}
	if len(e.Consumes) > 0 {
		parts = append(parts, "consumes "+strings.Join(e.Consumes, ", "))
	}
	if len(e.BuildsOnBase) > 0 {
		parts = append(parts, "builds against "+strings.Join(e.BuildsOnBase, ", ")+" as it is on the base branch")
	}
	parts = append(parts, waits...)
	title := e.Title
	if e.Project != "" {
		title = strings.TrimSpace(title + " (project " + e.Project + ")")
	}
	if title != "" {
		parts = append([]string{title}, parts...)
	}
	return strings.Join(parts, "; ")
}
