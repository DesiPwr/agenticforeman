package api

import (
	"cmp"
	"time"
)

// DefaultPlanTimeCap is the longest one architect turn may run when a plan
// gives no time cap. afm plan's --time-cap flag and POST /plans both read
// it, so a plan from the UI runs as one from the command line does.
const DefaultPlanTimeCap = 20 * time.Minute

// WithDefaults fills the time cap and usage limit a plan leaves out with
// afm plan's defaults. Neither may be zero: the architect's runner refuses
// to start without them.
func (o PlanOptions) WithDefaults() PlanOptions {
	o.TimeCap = cmp.Or(o.TimeCap, DefaultPlanTimeCap)
	o.UsageMax = cmp.Or(o.UsageMax, DefaultSettings().UsageMax)
	return o
}

// WithDefaults fills the time cap and usage limit a run leaves out with
// afm start's defaults, which its flags read from DefaultSettings too.
// Zero is no run's value for either, so it reads as left out.
func (o RunOptions) WithDefaults() RunOptions {
	d := DefaultSettings()
	o.TimeCap = cmp.Or(o.TimeCap, time.Duration(d.TurnTimeout))
	o.UsageMax = cmp.Or(o.UsageMax, d.UsageMax)
	return o
}
