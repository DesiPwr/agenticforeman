package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// sessionSwitches are the switches the operator's Claude session acts on,
// with the words afm inbox says them in: whether it merges ready pull
// requests without asking, and whether it reaches the operator when away
// (docs/operator-session.md). The others change what afm itself
// does, so the session need not read them.
var sessionSwitches = []struct{ name, words string }{
	{api.SwitchMerge, "automatic merging"},
	{api.SwitchAway, "reach you when away"},
}

// readSwitches reads every server's switches. A server too old to have
// them has none to say, which is no error.
func readSwitches(ctx context.Context, c *api.Client) ([]api.ServerSwitches, error) {
	ss, err := c.ServerSwitches(ctx)
	if errors.Is(err, api.ErrNotFound) {
		return nil, nil
	}
	return ss, err //nolint:wrapcheck // the client's errors name the call
}

// printSwitches says, server by server, the switches the session acts on,
// as afm inbox prints them after the feed.
func printSwitches(w io.Writer, ss []api.ServerSwitches) error {
	if len(ss) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("\nSwitches\n")
	for _, s := range ss {
		if s.Error != "" {
			fmt.Fprintf(&b, "%snot read: %s\n", serverPrefix(s.Server), s.Error)
			continue
		}
		var parts []string
		for _, sw := range sessionSwitches {
			parts = append(parts, sw.words+": "+onOff(switchOn(s.Switches, sw.name)))
		}
		fmt.Fprintf(&b, "%s%s\n", serverPrefix(s.Server), strings.Join(parts, "; "))
	}
	return say(w, "%s", b.String())
}

func switchOn(sw []api.Switch, name string) bool {
	i := slices.IndexFunc(sw, func(s api.Switch) bool { return s.Name == name })
	return i >= 0 && sw[i].On
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}
