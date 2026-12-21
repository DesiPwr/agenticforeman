package capacity

import (
	"context"
	"time"
)

// DefaultProbeEvery is how often the checks read plan usage outside a turn.
// The weekly figure moves slowly, and each probe starts a CLI process.
const DefaultProbeEvery = 10 * time.Minute

// UsageProbe reads plan usage outside a turn, so it is known before a run's
// first agent starts. Its figure reaches the gate through PlanUsage, the
// same as the turns' reports. *app's usage probe over *claudecli.Runner is
// one.
type UsageProbe interface {
	ProbeUsage(ctx context.Context) error
}

// probeIfDue runs the probe before the first check and then every
// ProbeEvery. A failed probe leaves usage unknown, which PlanUsage counts
// as nothing more than the turns reported; it is logged once until a probe
// reads again, so a changed /usage format does not fill the log.
func (g *Gate) probeIfDue(ctx context.Context) {
	if g.Probe == nil {
		return
	}
	g.probeMu.Lock()
	defer g.probeMu.Unlock()
	now := g.clock()
	every := g.ProbeEvery
	if every <= 0 {
		every = DefaultProbeEvery
	}
	if !g.probedAt.IsZero() && now.Sub(g.probedAt) < every {
		return
	}
	g.probedAt = now
	err := g.Probe.ProbeUsage(ctx)
	switch {
	case err == nil:
		g.probeFailing = false
	case !g.probeFailing:
		g.probeFailing = true
		if g.Log != nil {
			g.Log.Warn("plan usage probe failed; weekly usage is unknown until a probe reads it, so turns' reports count alone",
				"err", err)
		}
	}
}

func (g *Gate) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}
