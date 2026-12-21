package store

import (
	"context"
	"errors"
	"fmt"
)

// The records the conductor reads to put a run's open requests to the
// architect during a build: proposed contracts and who makes and uses each
// surface.

// PendingContracts returns the run's proposed contract versions that are
// neither frozen nor refused and newer than the surface's frozen version,
// oldest first. Each waits for the architect.
func (s *Store) PendingContracts(ctx context.Context, runID int64) ([]ContractVersion, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("pending contracts in run %d", runID), scanContractVersion,
		`SELECT `+contractVersionColumns+` FROM contract_versions v
		 JOIN contracts c ON c.run_id = v.run_id AND c.repo = v.repo AND c.surface = v.surface
		 WHERE v.run_id = ? AND v.frozen_at = '' AND v.refused_at = '' AND v.version > c.frozen_version
		 ORDER BY v.created_at, v.surface, v.repo, v.version`, runID)
}

// RefuseContract records that the architect refused a proposed version, and
// why. A frozen version cannot be refused; a version the run does not have
// returns an error wrapping ErrNotFound.
func (s *Store) RefuseContract(ctx context.Context, runID int64, surface string, version int, reason string) error {
	what := fmt.Sprintf("refuse contract %s v%d in run %d", surface, version, runID)
	sf, err := resolveRef(ctx, s.db, what, runID, surface)
	if err != nil {
		return err
	}
	var frozen string
	err = s.db.QueryRowContext(ctx,
		`SELECT frozen_at FROM contract_versions WHERE run_id = ? AND repo = ? AND surface = ? AND version = ?`,
		runID, sf.repo, sf.name, version).Scan(&frozen)
	if err != nil {
		return notFound(err, what)
	}
	if frozen != "" {
		return fmt.Errorf("%s: %w", what, errors.New("it is frozen"))
	}
	return execOne(ctx, s.db, what,
		`UPDATE contract_versions SET refused_at = ?, refused_reason = ?
		 WHERE run_id = ? AND repo = ? AND surface = ? AND version = ? AND frozen_at = ''`,
		s.stamp(), reason, runID, sf.repo, sf.name, version)
}

// ProducedWithConsumers returns the surfaces a ticket produces that another
// ticket in the plan consumes and that have no frozen contract yet, by name:
// the ones whose contract it must write first. A frozen one is left out, as
// proposing it again would make a new version that pauses its consumers.
func (s *Store) ProducedWithConsumers(ctx context.Context, runID int64, ticket string) ([]Surface, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("surfaces %s produces for others in run %d", ticket, runID), scanSurface,
		`SELECT `+surfaceColumns+`
		 FROM ticket_surfaces ts JOIN surfaces sf ON sf.run_id = ts.run_id AND sf.repo = ts.repo AND sf.name = ts.surface
		 LEFT JOIN contracts c ON c.run_id = ts.run_id AND c.repo = ts.repo AND c.surface = ts.surface
		 WHERE ts.run_id = ? AND ts.ticket_key = ? AND ts.relation = 'produces' AND COALESCE(c.frozen_version, 0) = 0
		   AND EXISTS (SELECT 1 FROM ticket_surfaces o WHERE o.run_id = ts.run_id AND o.repo = ts.repo AND o.surface = ts.surface
		               AND o.relation = 'consumes' AND o.ticket_key <> ts.ticket_key)
		 ORDER BY sf.name, sf.repo`, runID, ticket)
}

// ProducersOf returns the tickets producing a run's surface, by key.
func (s *Store) ProducersOf(ctx context.Context, runID int64, surface string) ([]string, error) {
	what := fmt.Sprintf("producers of %s in run %d", surface, runID)
	sf, err := resolveRef(ctx, s.db, what, runID, surface)
	if err != nil {
		return nil, err
	}
	return queryAll(ctx, s.db, what, scanString,
		`SELECT ticket_key FROM ticket_surfaces WHERE run_id = ? AND repo = ? AND surface = ? AND relation = 'produces' ORDER BY ticket_key`,
		runID, sf.repo, sf.name)
}
