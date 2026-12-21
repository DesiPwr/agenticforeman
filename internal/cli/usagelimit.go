package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// parseUsageLimit parses afm usage-limit: with --set it sets the
// server's plan usage limit, and either way it says the limit.
func (a App) parseUsageLimit(args []string) (apiCall, error) {
	fs := flag.NewFlagSet("afm usage-limit", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	set := fs.String("set", "", "the plan usage limit: a fraction such as 0.85, or a percent such as 85%")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		fmt.Fprintln(a.Stderr, "afm usage-limit: usage: afm usage-limit [--set 0.85|85%]")
		return nil, errUsage
	}
	limit := 0.0
	if *set != "" {
		v, err := readLimit(*set)
		if err != nil {
			fmt.Fprintf(a.Stderr, "afm usage-limit: %v\n", err)
			return nil, errUsage
		}
		limit = v
	}
	by := a.operator()
	return func(ctx context.Context, c *api.Client, w io.Writer) error {
		var u api.UsageLimit
		var err error
		if limit != 0 {
			u, err = c.SetUsageLimit(ctx, limit, by)
		} else {
			u, err = c.UsageLimit(ctx)
		}
		if err != nil {
			return err //nolint:wrapcheck // the server says why
		}
		_, err = fmt.Fprintf(w, "The plan usage limit is %.0f%% (the default is %.0f%%): a machine at or over it takes no new ticket or turn. "+
			"Set it with afm usage-limit --set 85%%.\n", u.Limit*100, u.Default*100)
		return err //nolint:wrapcheck // a write to the terminal
	}, nil
}

// readLimit reads a limit given as a fraction (0.85) or a percent (85%),
// above 0 and at most 1.
func readLimit(s string) (float64, error) {
	pct := strings.HasSuffix(s, "%")
	v, err := strconv.ParseFloat(strings.TrimSuffix(s, "%"), 64)
	if err != nil {
		return 0, fmt.Errorf("the limit %q is not a fraction such as 0.85 or a percent such as 85%%", s)
	}
	if pct {
		v /= 100
	}
	if v <= 0 || v > 1 {
		return 0, fmt.Errorf("the limit %q must be above 0 and at most 100%%", s)
	}
	return v, nil
}
