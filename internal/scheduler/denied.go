package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// notGrantedSince are the tools an agent of the ticket (its builder or
// gate reviewer) was refused as not granted since its last stall, each
// once, in the order first refused.
func (j *job) notGrantedSince(ctx context.Context) []string {
	kinds := append([]string{EventAgentToolDenied}, StallEventKinds...)
	evs, err := j.s.d.Store.ListKindEvents(ctx, j.s.cfg.RunID, kinds...)
	if err != nil {
		j.s.log.Warn("read the tools agents were not granted", "ticket", j.t.Key, "err", err)
		return nil
	}
	var out []string
	for _, e := range evs {
		if e.Kind != EventAgentToolDenied {
			if e.Subject == j.t.Key {
				out = nil
			}
			continue
		}
		var b struct {
			Ticket string `json:"ticket"`
			Tool   string `json:"tool"`
		}
		if json.Unmarshal([]byte(e.Body), &b) != nil || b.Ticket != j.t.Key || b.Tool == "" || slices.Contains(out, b.Tool) {
			continue
		}
		out = append(out, b.Tool)
	}
	return out
}

// withNotGranted names, after cause, each tool in tools as refused for not
// being granted: afm did not give the agent the tool, so its service was
// never called, and the operator should not read it as down. With none it
// is cause as it is.
func withNotGranted(cause error, tools []string) error {
	if len(tools) == 0 {
		return cause
	}
	lines := make([]string, len(tools))
	for i, t := range tools {
		lines[i] = t + " was refused as not granted"
	}
	return fmt.Errorf("%w; %s: the agent was not given the tool, so its service was never called", cause, strings.Join(lines, "; "))
}
