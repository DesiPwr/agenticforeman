package api

import (
	"fmt"
	"strings"
)

// CleanTickets is picked ticket keys trimmed, each once, in the order
// given. A blank key, or one with a space or comma in it, is refused with
// an error wrapping ErrInvalid: trackers are sent keys comma-separated.
func CleanTickets(keys []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, k := range keys {
		k = strings.TrimSpace(k)
		switch {
		case k == "":
			return nil, fmt.Errorf("--ticket must not be blank: %w", ErrInvalid)
		case strings.ContainsAny(k, ", \t\n"):
			return nil, fmt.Errorf("--ticket %q is not one ticket key: %w", k, ErrInvalid)
		case seen[k]:
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	return out, nil
}
