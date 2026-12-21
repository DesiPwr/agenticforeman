package plan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// ErrNotPlanned is wrapped when a ticket asked of a plan is not one it
// plans, such as one it held for a person.
var ErrNotPlanned = errors.New("not planned")

// CriteriaSum is a short sum of a description's acceptance criteria, empty
// when it has none. Only the criteria count, so editing the rest of the
// description is not a change of what the ticket must do.
func CriteriaSum(desc string) string {
	c := strings.TrimSpace(tracker.Criteria(desc))
	if c == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(c))
	return hex.EncodeToString(sum[:8])
}

// rerunGraph is what recording a rerun's plan needs of the store.
type rerunGraph interface {
	recorder
	SaveSurface(ctx context.Context, sf store.Surface) error
}

// Rerun records in run runID a plan of key alone, taken from old as a
// person approved it: the same surfaces, naming, repos and bases, and
// key's entry with its repo, edges and names. Its graph is derived again
// for one ticket, as a plan of that ticket alone would be. A key old does
// not plan wraps ErrNotPlanned.
func Rerun(ctx context.Context, g rerunGraph, runID int64, old Plan, key string) (Plan, error) {
	e, ok := old.Ticket(key)
	if !ok {
		return Plan{}, fmt.Errorf("rerun %s: the plan does not plan it: %w", key, ErrNotPlanned)
	}
	for _, s := range old.Surfaces {
		sf := storedSurface(runID, s)
		if err := g.SaveSurface(ctx, sf); err != nil {
			return Plan{}, fmt.Errorf("rerun %s: %w", key, err)
		}
	}
	pl := Derive(old.Surfaces, []Ticket{e.Ticket}, nil)
	pl.Tickets[0].Branch, pl.Tickets[0].PRTitle = e.Branch, e.PRTitle
	pl.SurfacesFrom, pl.SurfaceMap, pl.SurfaceMaps = old.SurfacesFrom, old.SurfaceMap, old.SurfaceMaps
	pl.Naming, pl.RepoNaming = old.Naming, old.RepoNaming
	pl.Base, pl.RepoBases, pl.Repos = old.Base, old.RepoBases, old.Repos
	pl.Picked = []string{key}
	if err := record(ctx, g, runID, pl); err != nil {
		return Plan{}, fmt.Errorf("rerun %s: %w", key, err)
	}
	return pl, nil
}
