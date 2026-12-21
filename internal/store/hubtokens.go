package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"
)

// ErrRevoked is returned, wrapped, for a hub token the conductor revoked.
var ErrRevoked = errors.New("revoked")

// HubToken is who a hub token says its agent is. The conductor issues one
// when it starts an agent, and the hub takes the agent's identity from it
// rather than from anything the agent could set.
type HubToken struct {
	RunID     int64
	Role      string
	Agent     string
	Ticket    string
	CreatedAt time.Time
}

// HubRoles returns the roles a hub token can carry. The hub serves exactly
// these, so a token for any other role could never be used.
func HubRoles() []string {
	return []string{"architect", "builder", "db", "qa", "reviewer"}
}

// tokenBytes of randomness make a token that cannot be guessed, so a plain
// SHA-256 is enough to store it: there is no small space to search.
const tokenBytes = 32

// IssueHubToken records a new token for the agent t names and returns its
// secret. Only the secret's hash is stored; the secret is not kept anywhere
// else, so the caller must pass it on now. The run must exist.
func (s *Store) IssueHubToken(ctx context.Context, t HubToken) (string, error) {
	if !slices.Contains(HubRoles(), t.Role) {
		return "", fmt.Errorf("issue hub token for %s in run %d: unknown role %q, want one of %v", t.Agent, t.RunID, t.Role, HubRoles())
	}
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("issue hub token in run %d: %w", t.RunID, err)
	}
	secret := base64.RawURLEncoding.EncodeToString(b)
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO hub_tokens (hash, run_id, role, agent, ticket_key, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		hashToken(secret), t.RunID, t.Role, t.Agent, t.Ticket, s.stamp())
	if err != nil {
		return "", fmt.Errorf("issue hub token for %s in run %d: %w", t.Agent, t.RunID, err)
	}
	return secret, nil
}

// HubTokenFor returns the run's token with the given secret. A secret that
// is unknown, or belongs to another run, is an error wrapping ErrNotFound;
// a revoked one wraps ErrRevoked.
func (s *Store) HubTokenFor(ctx context.Context, runID int64, secret string) (HubToken, error) {
	var t HubToken
	var created, revoked string
	err := s.db.QueryRowContext(ctx,
		`SELECT run_id, role, agent, ticket_key, created_at, revoked_at FROM hub_tokens WHERE run_id = ? AND hash = ?`,
		runID, hashToken(secret)).Scan(&t.RunID, &t.Role, &t.Agent, &t.Ticket, &created, &revoked)
	if err != nil {
		return HubToken{}, notFound(err, fmt.Sprintf("hub token in run %d", runID))
	}
	if revoked != "" {
		return HubToken{}, fmt.Errorf("hub token for %s in run %d: %w", t.Agent, runID, ErrRevoked)
	}
	if t.CreatedAt, err = parseTime(created); err != nil {
		return HubToken{}, err
	}
	return t, nil
}

// RevokeHubToken stops the run's token with the given secret from serving a
// hub again. Revoking it twice is not an error and keeps the first time. A
// secret the run did not issue is an error wrapping ErrNotFound.
func (s *Store) RevokeHubToken(ctx context.Context, runID int64, secret string) error {
	return execOne(ctx, s.db, fmt.Sprintf("revoke hub token in run %d", runID),
		`UPDATE hub_tokens SET revoked_at = CASE revoked_at WHEN '' THEN ? ELSE revoked_at END WHERE run_id = ? AND hash = ?`,
		s.stamp(), runID, hashToken(secret))
}

func hashToken(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}
