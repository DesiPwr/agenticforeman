package app

import (
	"cmp"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/pack"
)

// ciNoChecks is how long a head may have no check before afm decides its
// repo reports none, the project's over the pack's (zero is afm's
// default), and whether CI then passes: allowed if either allows it.
func ciNoChecks(o cli.RunOptions, p pack.Pack) (time.Duration, bool) {
	return cmp.Or(o.CINoChecksGrace, p.CI.NoChecksGrace), o.CIAllowNoChecks || p.CI.AllowNoChecks
}
