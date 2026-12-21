package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventHubRefused records a hub that would not start for a token.
const EventHubRefused = "hub_refused"

// Hub serves the hub's tools to the agent o.Token was issued for. It never
// creates a store: an agent is only started for a run afm already recorded.
// A missing, unknown, revoked or other run's token serves nothing, and the
// refusal is written to the run's event log.
func Hub(ctx context.Context, o cli.HubOptions, r io.Reader, w io.Writer) error {
	if o.Network() {
		return forwardHub(ctx, o, r, w)
	}
	st, err := openExisting(ctx, o.Store, o.RunID)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	s, err := hubFor(ctx, st, o)
	if err != nil {
		return refuse(ctx, st, o.RunID, err)
	}
	return s.Serve(ctx, r, w) //nolint:wrapcheck // hub errors say what is wrong
}

// hubFor builds the server for the token's agent, whose identity is the
// store's record of the token and nothing else.
func hubFor(ctx context.Context, st *store.Store, o cli.HubOptions) (*hub.Server, error) {
	if o.Token == "" {
		return nil, fmt.Errorf("no hub token in %s", cli.HubTokenEnv)
	}
	t, err := st.HubTokenFor(ctx, o.RunID, o.Token)
	if err != nil {
		return nil, err //nolint:wrapcheck // the error says why the token is no good
	}
	s, err := hub.New(st, hub.Identity{RunID: t.RunID, Role: t.Role, Agent: t.Agent, Ticket: t.Ticket})
	if err != nil {
		return nil, err //nolint:wrapcheck // hub errors say what is wrong
	}
	// An agent's one test in the stack waits for room on this machine as
	// every in-stack check does, through the lock file the conductor's
	// queues share.
	if r, err := st.GetRun(ctx, t.RunID); err == nil {
		s = s.WithAdmit(runCheckQueue(st, r, o.Store, dockerReader{}, nil))
	}
	return s, nil
}

// refuse logs why a hub would not start and returns that as its error. The
// reason never contains the token itself.
func refuse(ctx context.Context, st *store.Store, runID int64, why error) error {
	err := fmt.Errorf("refused: %w", why)
	if _, logErr := st.AppendEvent(ctx, store.Event{RunID: runID, Kind: EventHubRefused, Subject: "hub", Body: err.Error()}); logErr != nil {
		return errors.Join(err, fmt.Errorf("log the refusal: %w", logErr))
	}
	return err
}

// HubMCPConfig is the MCP config (for the Claude CLI's --mcp-config) that
// starts afm, at the path afm, as the hub for one agent of a run. The token
// goes in the server's environment, not its arguments.
func HubMCPConfig(afm, storePath string, runID int64, token string) ([]byte, error) {
	type server struct {
		Command string            `json:"command"`
		Args    []string          `json:"args"`
		Env     map[string]string `json:"env"`
	}
	cfg := map[string]map[string]server{"mcpServers": {hub.MCPServer: {
		Command: afm,
		Args:    []string{"hub", "--store", storePath, "--run", strconv.FormatInt(runID, 10)},
		Env:     map[string]string{cli.HubTokenEnv: token},
	}}}
	b, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("encode hub MCP config: %w", err)
	}
	return b, nil
}
