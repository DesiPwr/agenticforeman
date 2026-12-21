package app

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
)

// makeDefaults are the targets a run with no checks of its own falls back
// to, each only if the repo's Makefile already has it.
var makeDefaults = []string{"lint", "test"}

// withDefaultChecks gives a run that names no --check its checks. A repo
// whose pack recipe gives checks runs those alone; otherwise the repo's own
// make lint and make test, if its Makefile has both. Anything else is
// refused, naming what is missing, rather than leaving a builder to add
// the targets to a repo that does not want them.
func withDefaultChecks(o cli.RunOptions, recipe bool) (cli.RunOptions, error) {
	if len(o.Checks) > 0 || (recipe && len(o.StackChecks) > 0) {
		return o, nil
	}
	have, err := makeTargets(o.Repo)
	if err != nil {
		return o, err
	}
	var missing []string
	for _, t := range makeDefaults {
		if !have[t] {
			missing = append(missing, "make "+t)
		}
	}
	if len(missing) > 0 {
		return o, fmt.Errorf("run option --check: the repo's Makefile has no %s target, and no pack recipe gives the repo's checks: "+
			"give each check with --check on afm plan, afm start or afm run, keep them on its project with afm project set <name> check=<command>, "+
			"give a held repo's with --with-repo owner/name=<dir>,check=<command>, or add a [stacks.<name>] recipe with checks to the pack: %w",
			strings.Join(missing, " or "), api.ErrInvalid)
	}
	o.Checks = make([]string, len(makeDefaults))
	for i, t := range makeDefaults {
		o.Checks[i] = "make " + t
	}
	return o, nil
}

// makeTargets reads the targets the Makefile in the repo's clone defines,
// none when it has no Makefile. It reads the file, never runs make, so a
// repo's Makefile runs nothing on afm's machine.
func makeTargets(repo string) (map[string]bool, error) {
	targets := map[string]bool{}
	// make reads the first of these it finds, and only that one.
	for _, name := range []string{"GNUmakefile", "makefile", "Makefile"} {
		f, err := os.Open(filepath.Join(repo, name)) //nolint:gosec // G304: the operator's own clone
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read the repo's Makefile: %w", err)
		}
		return targets, readTargets(f, targets)
	}
	return targets, nil
}

// readTargets adds the targets f's rules name to targets, and closes f.
func readTargets(f *os.File, targets map[string]bool) error {
	defer f.Close() //nolint:errcheck // read only
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		for _, t := range ruleTargets(sc.Text()) {
			targets[t] = true
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("read the repo's Makefile: %w", err)
	}
	return nil
}

// ruleTargets are the targets a Makefile line's rule names: the words
// before its colon. A recipe line (tab first), a comment and a variable
// assignment (=, :=, ::=, ?=) name none.
func ruleTargets(line string) []string {
	if strings.HasPrefix(line, "\t") || strings.HasPrefix(strings.TrimSpace(line), "#") {
		return nil
	}
	before, after, ok := strings.Cut(line, ":")
	if !ok || strings.Contains(before, "=") || strings.HasPrefix(after, "=") || strings.HasPrefix(after, ":=") {
		return nil
	}
	words := strings.Fields(before)
	return slices.DeleteFunc(words, func(w string) bool { return strings.HasPrefix(w, ".") || strings.ContainsAny(w, "$%") })
}
