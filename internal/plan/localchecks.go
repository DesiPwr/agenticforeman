package plan

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/tracker"
	"github.com/DesiPwr/agenticforeman/internal/workflows"
)

// LocalOnlyCriteria are the criteria in desc that name one of notOnPR: a
// check only a workflow a pull request does not start runs, such as an e2e
// suite run by hand. No such check ever reports on a pull request, so afm
// never waits for it on GitHub; the plan says so.
func LocalOnlyCriteria(desc string, notOnPR []string) []string {
	if len(notOnPR) == 0 {
		return nil
	}
	alts := make([]string, len(notOnPR))
	for i, n := range notOnPR {
		alts[i] = regexp.QuoteMeta(n)
	}
	names := regexp.MustCompile(`(?i)(^|[^\w])(` + strings.Join(alts, "|") + `)($|[^\w])`)
	var out []string
	for _, c := range tracker.CriteriaItems(desc) {
		if names.MatchString(c) {
			out = append(out, c)
		}
	}
	return out
}

// notOnPR are the checks of the repo in dir that no workflow runs on a
// pull request. A repo whose workflows cannot be read has none flagged.
func notOnPR(dir string) []string {
	if dir == "" {
		return nil
	}
	wfs, err := workflows.Read(dir)
	if err != nil {
		return nil
	}
	return wfs.NotOnPR()
}

// formatLocalOnly lists criteria naming a check no pull request runs, so a
// person knows afm meets them by the builder's recorded run, not GitHub.
func formatLocalOnly(b *strings.Builder, p Plan) {
	var lines []string
	for _, key := range p.Order {
		if e, ok := p.Ticket(key); ok {
			for _, c := range e.LocalOnly {
				lines = append(lines, fmt.Sprintf("  %s: %s\n", e.Key, c))
			}
		}
	}
	if len(lines) == 0 {
		return
	}
	b.WriteString("\nCriteria naming a check no workflow runs on pull requests (afm will not wait for it on GitHub; " +
		"the builder's run of it through run_check on the pull request's head meets it, so name its command " +
		localOnlyWhere(p) + " if it is not one of the run's checks):\n")
	b.WriteString(strings.Join(lines, ""))
}

// localOnlyWhere says where a person names a local-only check for p's
// run: the project's own setting when its project has no pack, else the
// pack's [ci] local_only.
func localOnlyWhere(p Plan) string {
	if p.LocalOnlyProject != "" {
		return fmt.Sprintf("with afm project set %s ci_local_only=<command>", p.LocalOnlyProject)
	}
	return "in the pack's [ci] local_only"
}
