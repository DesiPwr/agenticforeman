package store

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestHubTokens(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	other := mustCreateRun(t, s)

	grant := HubToken{RunID: run.ID, Role: "builder", Agent: "builder-DEV-1", Ticket: "DEV-1"}
	secret, err := s.IssueHubToken(ctx, grant)
	if err != nil {
		t.Fatalf("IssueHubToken: %v", err)
	}
	if len(secret) < 40 {
		t.Errorf("IssueHubToken = %q, want a long random secret", secret)
	}
	again, err := s.IssueHubToken(ctx, grant)
	if err != nil || again == secret {
		t.Errorf("second IssueHubToken = %q, %v; want a different secret", again, err)
	}

	got, err := s.HubTokenFor(ctx, run.ID, secret)
	if err != nil {
		t.Fatalf("HubTokenFor: %v", err)
	}
	want := grant
	want.CreatedAt = fixedNow
	if got != want {
		t.Errorf("HubTokenFor = %+v, want %+v", got, want)
	}

	if _, err := s.HubTokenFor(ctx, other.ID, secret); !errors.Is(err, ErrNotFound) {
		t.Errorf("HubTokenFor in another run = %v, want ErrNotFound", err)
	}
	if _, err := s.HubTokenFor(ctx, run.ID, "made-up"); !errors.Is(err, ErrNotFound) {
		t.Errorf("HubTokenFor with an unknown secret = %v, want ErrNotFound", err)
	}
	if _, err := s.HubTokenFor(ctx, run.ID, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("HubTokenFor with no secret = %v, want ErrNotFound", err)
	}

	if err := s.RevokeHubToken(ctx, run.ID, secret); err != nil {
		t.Fatalf("RevokeHubToken: %v", err)
	}
	if _, err := s.HubTokenFor(ctx, run.ID, secret); !errors.Is(err, ErrRevoked) {
		t.Errorf("HubTokenFor after revoke = %v, want ErrRevoked", err)
	}
	if _, err := s.HubTokenFor(ctx, run.ID, again); err != nil {
		t.Errorf("revoking one token touched another: %v", err)
	}
	if err := s.RevokeHubToken(ctx, other.ID, again); !errors.Is(err, ErrNotFound) {
		t.Errorf("RevokeHubToken from another run = %v, want ErrNotFound", err)
	}
	if _, err := s.IssueHubToken(ctx, HubToken{RunID: other.ID + 100, Role: "builder", Agent: "b"}); err == nil {
		t.Error("IssueHubToken for a run that does not exist succeeded, want an error")
	}
}

func TestRevokeHubTokenTwice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	secret, err := s.IssueHubToken(ctx, HubToken{RunID: run.ID, Role: "builder", Agent: "b"})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if err := s.RevokeHubToken(ctx, run.ID, secret); err != nil {
			t.Errorf("RevokeHubToken #%d = %v, want success", i+1, err)
		}
	}
	if _, err := s.HubTokenFor(ctx, run.ID, secret); !errors.Is(err, ErrRevoked) {
		t.Errorf("HubTokenFor after two revokes = %v, want ErrRevoked", err)
	}
	if err := s.RevokeHubToken(ctx, run.ID, "made-up"); !errors.Is(err, ErrNotFound) {
		t.Errorf("RevokeHubToken with an unknown secret = %v, want ErrNotFound", err)
	}
}

func TestIssueHubTokenRefusesUnknownRole(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	for _, role := range []string{"", "admin", "Builder"} {
		if _, err := s.IssueHubToken(ctx, HubToken{RunID: run.ID, Role: role, Agent: "a"}); err == nil {
			t.Errorf("IssueHubToken with role %q succeeded, want an error", role)
		}
	}
	for _, role := range HubRoles() {
		if _, err := s.IssueHubToken(ctx, HubToken{RunID: run.ID, Role: role, Agent: role}); err != nil {
			t.Errorf("IssueHubToken with role %q: %v", role, err)
		}
	}
}

func TestHubTokensAreStoredHashed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, _ := openTest(t)
	run := mustCreateRun(t, s)
	secret, err := s.IssueHubToken(ctx, HubToken{RunID: run.ID, Role: "architect", Agent: "architect"})
	if err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := s.db.QueryRowContext(ctx, `SELECT hash FROM hub_tokens`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == secret || strings.Contains(stored, secret) || stored != hashToken(secret) {
		t.Errorf("stored %q for secret %q, want only its hash", stored, secret)
	}
}
