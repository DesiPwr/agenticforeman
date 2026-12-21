package scheduler

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// unreachableSince is each pack tool the hub recorded as unreachable for
// the ticket since its last stall, such as a staging database's query tool
// with the VPN off, from its builder or its gate reviewer. Events that
// cannot be read give none.
func (j *job) unreachableSince(ctx context.Context) []hub.UnreachableBody {
	kinds := append([]string{hub.EventToolUnreachable}, StallEventKinds...)
	evs, err := j.s.d.Store.ListSubjectEvents(ctx, j.s.cfg.RunID, j.t.Key, kinds...)
	if err != nil {
		j.s.log.Warn("read unreachable pack tools", "ticket", j.t.Key, "err", err)
		return nil
	}
	var seen []hub.UnreachableBody
	for _, e := range evs {
		if e.Kind != hub.EventToolUnreachable {
			seen = nil
			continue
		}
		var b hub.UnreachableBody
		if json.Unmarshal([]byte(e.Body), &b) != nil || b.Tool == "" {
			continue
		}
		b.Server = cmp.Or(b.Server, hub.ToolServer(b.Tool))
		seen = append(seen, b)
	}
	return seen
}

// EventAgentToolDenied is the driver's record of an agent's tool call the
// runtime refused as not granted (runtime.EventToolDenied).
const EventAgentToolDenied = "agent_" + runtime.EventToolDenied

// withUnreachable names, after cause, each tool in seen: the operator can
// bring it back, where a builder retry cannot. With none it is cause as it
// is.
func withUnreachable(cause error, seen []hub.UnreachableBody) error {
	var lines []string
	for _, b := range seen {
		line := fmt.Sprintf("%s was unreachable (%s)", b.Tool, b.Error)
		if !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return cause
	}
	return fmt.Errorf("%w; pack tool %s", cause, strings.Join(lines, "; "))
}

// unreachableServers are the MCP servers of the tools in seen, each once,
// in name order.
func unreachableServers(seen []hub.UnreachableBody) []string {
	var out []string
	for _, b := range seen {
		if b.Server != "" && !slices.Contains(out, b.Server) {
			out = append(out, b.Server)
		}
	}
	slices.Sort(out)
	return out
}
