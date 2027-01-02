package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/pack"
	"github.com/DesiPwr/agenticforeman/internal/resources"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// stackRoom reads what decides whether a recipe's stack can fit in Docker
// at all: Docker's memory, and the largest stack measured for a repo. A nil
// Docker reads nothing and warns of nothing; a nil Peak knows no peaks.
type stackRoom struct {
	Docker func(ctx context.Context) (resources.DockerMemory, error)
	Peak   func(ctx context.Context, repo string) (int64, error)
}

// storeRoom reads Docker with the docker CLI and peaks from st, which may
// be nil.
func storeRoom(st *store.Store) stackRoom {
	r := stackRoom{Docker: resources.Docker{}.Memory}
	if st != nil {
		r.Peak = st.StackPeak
	}
	return r
}

// need is what one ticket stack of r takes at its peak: the larger of the
// recipe's memory, the peak measured for its repo and measured, with where
// the figure came from.
func (s stackRoom) need(ctx context.Context, r pack.Recipe, measured int64) (int64, string) {
	need, from := r.Memory, "the recipe's memory"
	if s.Peak != nil {
		// A repo never measured has no peak; that is no failure.
		if peak, err := s.Peak(ctx, r.Repo); err == nil && peak > need {
			need, from = peak, "measured by a try or run"
		}
	}
	if measured > need {
		need, from = measured, "measured by this try"
	}
	return need, from
}

// warnings says of each recipe whose stack needs more than Docker's whole
// memory that its stacks would be killed, and how to raise the limit.
// measured is a peak just taken, as by a try, counted for every recipe.
func (s stackRoom) warnings(ctx context.Context, recipes []pack.Recipe, measured int64) []string {
	if s.Docker == nil || len(recipes) == 0 {
		return nil
	}
	d, err := s.Docker(ctx)
	if err != nil {
		return []string{fmt.Sprintf("afm could not read Docker's memory, so cannot say whether the stacks fit in it: %v", err)}
	}
	var out []string
	for _, r := range recipes {
		need, from := s.need(ctx, r, measured)
		if need <= d.TotalBytes {
			continue
		}
		name := "The stack"
		if r.Name != "" {
			name = "[stacks." + r.Name + "]"
		}
		gib := (need + capacity.DefaultDockerMargin + 1<<30 - 1) >> 30
		out = append(out, fmt.Sprintf(
			"%s needs %s at its peak (%s), more than Docker's whole memory of %s, so its stacks would be killed for memory. "+
				"Raise Docker's memory to at least %d GiB: in Docker Desktop, Settings, Resources, Memory limit; with colima, colima stop, then colima start --memory %d.",
			name, resources.FormatBytes(need), from, resources.FormatBytes(d.TotalBytes), gib, gib))
	}
	return out
}

// recordPeak keeps the measured peak of one stack of repo, so later runs
// plan for it. Failing to keep it only costs that plan, so it is logged,
// not returned.
func recordPeak(ctx context.Context, st *store.Store, repo, stack string, peak int64, warn func(msg string, args ...any)) {
	if st == nil || repo == "" || peak <= 0 {
		return
	}
	if err := st.RecordStackPeak(context.WithoutCancel(ctx), repo, stack, peak); err != nil && !errors.Is(err, context.Canceled) {
		warn("record stack peak", "repo", repo, "err", err)
	}
}
