package pack

import (
	"errors"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/reference"
)

// referenceKeys are the keys a [[reference]] entry may hold.
var referenceKeys = []string{"repo", "path", "ref"}

// readReferences reads every [[reference]] entry: a repo agents may read
// but never change, its local clone (relative to the pack's directory) and
// an optional ref it is pinned to. One repo listed twice is refused, since
// a ticket naming it could not tell which clone applies.
func readReferences(entries []table, dir string) ([]reference.Repo, error) {
	var out []reference.Repo
	for i, t := range entries {
		r := reader{t: t, section: "reference"}
		if err := r.only(referenceKeys); err != nil {
			return nil, fmt.Errorf("reference %d: %w", i+1, err)
		}
		ref := reference.Repo{Repo: strings.TrimSpace(r.str("repo")), Path: r.path("path", dir), Ref: strings.TrimSpace(r.str("ref"))}
		owner, name, _ := strings.Cut(ref.Repo, "/")
		switch {
		case r.err != nil:
			return nil, fmt.Errorf("reference %d: %w", i+1, r.err)
		case ref.Repo == "":
			return nil, fmt.Errorf("reference %d has no repo, the GitHub repo as owner/name", i+1)
		case owner == "" || name == "" || strings.Contains(name, "/"):
			return nil, fmt.Errorf("reference %d repo %q must be owner/name", i+1, ref.Repo)
		case strings.TrimSpace(ref.Path) == "":
			return nil, fmt.Errorf("reference %d (%s) has no path, the local clone it is read from", i+1, ref.Repo)
		}
		for _, o := range out {
			if strings.EqualFold(o.Repo, ref.Repo) {
				return nil, errors.New("reference repo " + ref.Repo + " is listed twice; list each repo once")
			}
		}
		out = append(out, ref)
	}
	return out, nil
}
