package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
)

// ConductorTokenFileEnv names the variable a worker's hub child finds the
// file holding its conductor token in: the path, never the token. It is
// test-only until per-machine keys land (cli.commands v2).
const ConductorTokenFileEnv = "AFM_CONDUCTOR_TOKEN_FILE" //nolint:gosec // the variable's name, not a credential

// ErrConductorRefused means the conductor refuses this machine: its
// credential, approval or record.
var ErrConductorRefused = errors.New("the conductor refuses this machine")

// ConductorCredential is the one place a worker, and every hub it starts,
// gets the Authorization header it sends the conductor.
type ConductorCredential interface {
	Authorization(ctx context.Context) (string, error)
}

// CredentialFrom is the worker's credential. Today's source is test-only:
// a bearer token read from tokenFile, or when that is empty from the file
// ConductorTokenFileEnv names. The per-machine key from afm worker join is
// to be another source here.
func CredentialFrom(getenv func(string) string, tokenFile string) (ConductorCredential, error) {
	if tokenFile == "" && getenv != nil {
		tokenFile = getenv(ConductorTokenFileEnv)
	}
	if tokenFile == "" {
		return nil, fmt.Errorf("no conductor token file: give --token-file, or set %s", ConductorTokenFileEnv)
	}
	b, err := os.ReadFile(tokenFile) //nolint:gosec // the operator names the file
	if err != nil {
		return nil, fmt.Errorf("read the conductor token: %w", err)
	}
	token := strings.TrimSpace(string(b))
	if token == "" {
		return nil, fmt.Errorf("the conductor token file %s is empty", tokenFile)
	}
	return bearer(token), nil
}

// bearer is a test-only token credential.
type bearer string

// Authorization is the bearer header. Its value is never printed.
func (b bearer) Authorization(context.Context) (string, error) { return "Bearer " + string(b), nil }

// String hides the token, so a credential logged by mistake shows none.
func (bearer) String() string { return "bearer(hidden)" }
