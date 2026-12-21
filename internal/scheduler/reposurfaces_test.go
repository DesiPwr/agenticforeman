package scheduler

import (
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/hub"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// A claim on o/web's config goes to the architect even when o/r's config,
// of the same name, is the DB agent's.
func TestOwnedByDBMatchesTheClaimsRepo(t *testing.T) {
	t.Parallel()
	surfaces := []store.Surface{
		{Repo: "o/r", Name: "config", Owner: hub.RoleDB},
		{Repo: "o/web", Name: "config"},
	}
	if ownedByDB(surfaces, store.Lease{Repo: "o/web", Surface: "config"}) {
		t.Error("o/web:config is routed to the DB agent, want the architect")
	}
	if !ownedByDB(surfaces, store.Lease{Repo: "o/r", Surface: "config"}) {
		t.Error("o/r:config is not routed to the DB agent")
	}
}

// An unfrozen surface, shown repo:name in a run of several repos, matches
// its own repo's pending proposal and no other repo's.
func TestPendingMatchesTheShownSurface(t *testing.T) {
	t.Parallel()
	pending := []store.ContractVersion{{Repo: "o/r", Surface: "api"}}
	if !hasPending(pending, "o/r:api") {
		t.Error("o/r:api has no pending proposal, want o/r's")
	}
	if hasPending(pending, "o/web:api") {
		t.Error("o/web:api matched o/r's pending proposal")
	}
	if !hasPending([]store.ContractVersion{{Repo: "o/afm", Surface: "api"}}, "api") {
		t.Error("in a one-repo run, api has no pending proposal")
	}
}
