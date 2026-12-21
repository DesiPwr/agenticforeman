package claudecli

import "encoding/json"

// HookSettings is the --settings file an agent's turn runs afm's hooks
// from, with no AI attribution on its commits and the repo's settings kept
// from turning the hooks off: the same file the adapter writes, for an
// agent run elsewhere, such as on a worker. failures sends failed
// MCP calls to the failure hook too, for an agent given operator servers.
func HookSettings(command func(event, root string) string, root string, failures bool) ([]byte, error) {
	return hookSettings(command, root, failures)
}

// GrantedPatterns are the Bash patterns of a turn's --allowedTools, which
// the hooks hold QA's shell commands to.
func GrantedPatterns(args []string) []string { return grantedPatterns(args) }

// WithServers adds the operator's servers to an MCP config, never
// replacing afm's hub.
func WithServers(mcp []byte, servers map[string]json.RawMessage) ([]byte, error) {
	return withServers(mcp, servers)
}
