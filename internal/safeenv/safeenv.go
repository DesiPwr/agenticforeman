// Package safeenv builds environments for processes that run code afm did not
// write: agents, and the checks that test their work.
package safeenv

import (
	"slices"
	"strings"
)

// Without returns base minus afm's own keys. Those processes never get them:
// afm does the tracker and GitHub work itself, and code holding these could
// act outside its sandbox. base is not changed.
func Without(base []string) []string {
	withheld := []string{"LINEAR_API_KEY", "GH_TOKEN", "GITHUB_TOKEN"}
	out := make([]string, 0, len(base))
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if slices.Contains(withheld, name) {
			continue
		}
		out = append(out, kv)
	}
	return out
}
