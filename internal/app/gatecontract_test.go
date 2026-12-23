package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/hub"
)

// allowedOf are the tools args' --allowedTools name.
func allowedOf(args []string) []string {
	var out []string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--allowedTools" {
			out = append(out, strings.Split(args[i+1], ",")...)
		}
	}
	return out
}

// gateAgents are the flags of each agent of a review round.
func gateAgents() map[string][]string {
	return map[string][]string{
		"reviewer":            reviewerArgs("", nil, false),
		"reviewer with skill": reviewerArgs("rt:branch-review", nil, true),
		"QA":                  qaArgs([]string{"make test"}, "", false),
	}
}

// The gate's agents run under dontAsk, so a hub tool they are not granted is
// denied: without contract_get a review of a ticket with a frozen contract
// cannot read it, and asks a person to skip the check.
func TestTheGatesAgentsMayReadFrozenContracts(t *testing.T) {
	t.Parallel()
	for name, args := range gateAgents() {
		if !slices.Contains(allowedOf(args), hub.ToolPrefix+"contract_get") {
			t.Errorf("%s is not granted contract_get: %q", name, args)
		}
	}
}

// Reading is all they get: neither a contract writing tool nor the whole hub.
func TestTheGatesAgentsMayNotWriteContracts(t *testing.T) {
	t.Parallel()
	for name, args := range gateAgents() {
		for _, tool := range allowedOf(args) {
			writes := strings.HasPrefix(tool, hub.ToolPrefix+"contract_") && tool != hub.ToolPrefix+"contract_get"
			if writes || tool == strings.TrimSuffix(hub.ToolPrefix, "__") || tool == hub.ToolPrefix+"*" {
				t.Errorf("%s is granted %s", name, tool)
			}
		}
	}
}
