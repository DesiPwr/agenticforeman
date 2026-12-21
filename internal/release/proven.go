package release

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrNotProven means no release has passed its trial on a latest server,
// so a proven server is not updated.
var ErrNotProven = errors.New("no release is proven yet")

// ProvenAfter is how long a latest server must have run a release before a
// proven server takes it.
const ProvenAfter = 24 * time.Hour

// Trial is how a release has done on one latest server since the server took
// it: the runs that finished, and the runs that ended stalled or with an afm
// error. Err is set when the server could not be asked.
type Trial struct {
	Server   string
	Version  string
	Since    time.Time
	Finished int
	Failed   int
	Err      error
}

// why is every condition that keeps the trial's release from being proven
// at now, or "" when there is none.
func (t Trial) why(now time.Time) string {
	switch {
	case t.Err != nil:
		return fmt.Sprintf("could not ask %s how its release has done: %v", t.Server, t.Err)
	case !IsRelease(t.Version):
		return fmt.Sprintf("%s runs %q, not a release", t.Server, t.Version)
	}
	var whys []string
	if age := now.Sub(t.Since); age < ProvenAfter {
		whys = append(whys, fmt.Sprintf("%s has run %s for %s, not yet %s", t.Server, t.Version, age.Round(time.Minute), ProvenAfter))
	}
	if t.Finished == 0 {
		whys = append(whys, fmt.Sprintf("no run on %s has finished since it took %s", t.Server, t.Version))
	}
	if t.Failed > 0 {
		whys = append(whys, fmt.Sprintf("%d run on %s ended stalled or with an afm error since it took %s", t.Failed, t.Server, t.Version))
	}
	return strings.Join(whys, "; ")
}

// ProvenRelease is the newest release a latest server has run for at least
// ProvenAfter, with at least one run finished and none ended stalled or with
// an afm error since it took it. With none, the error says, for each latest
// server, which condition is not met.
func ProvenRelease(trials []Trial, now time.Time) (string, error) {
	if len(trials) == 0 {
		return "", fmt.Errorf("%w: no server on the latest channel is named in ~/.afm/servers.toml to try releases first", ErrNotProven)
	}
	best := ""
	var whys []string
	for _, t := range trials {
		if w := t.why(now); w != "" {
			whys = append(whys, w)
			continue
		}
		if best == "" || Newer(t.Version, best) {
			best = t.Version
		}
	}
	if best == "" {
		return "", fmt.Errorf("%w: %s", ErrNotProven, strings.Join(whys, "; "))
	}
	return best, nil
}

// Behind is how many releases older is behind newer, reading afm's tags as
// numbered one patch apart and a new minor or major as starting again at
// .0. Something that is not a release counts as more than one behind.
func Behind(newer, older string) int {
	pn, okN := parts(newer)
	po, okO := parts(older)
	switch {
	case !okN || !Newer(newer, older):
		return 0
	case !okO:
		return 2
	case pn[0] == po[0] && pn[1] == po[1]:
		return pn[2] - po[2]
	}
	return pn[2] + 1
}
