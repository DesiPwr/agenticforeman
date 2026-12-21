package store

import (
	"context"
	"fmt"
	"time"
)

// SwapMachineState sets machine id's state to to only while it is one of
// from, and says whether it did. A check-in and the sweep that marks
// machines offline both change the state, so each changes it only from
// what it saw. A machine the store does not hold is a miss.
func (s *Store) SwapMachineState(ctx context.Context, id int64, from []string, to string) (bool, error) {
	what := fmt.Sprintf("set machine %d %s", id, to)
	if err := checkMachineState(to); err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	if err := s.machineExists(ctx, id); err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	if len(from) == 0 {
		return false, nil
	}
	states, err := jsonColumns(from)
	if err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE machines SET state = ? WHERE id = ? AND state IN (SELECT value FROM json_each(?))`, to, id, states[0])
	if err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	return n > 0, nil
}

// SeeMachine keeps when machine id was last heard from, and nothing else.
func (s *Store) SeeMachine(ctx context.Context, id int64, at time.Time) error {
	return execOne(ctx, s.db, fmt.Sprintf("see machine %d", id),
		`UPDATE machines SET last_seen = ? WHERE id = ?`, optionalStamp(at), id)
}

// SetMachineLink keeps what a machine's link report says (its addresses,
// the route it uses, the afm and pack it runs) and when it was seen,
// leaving every other field, its state above all, as it is.
func (s *Store) SetMachineLink(ctx context.Context, id int64, addresses []string, route, afm, pack string, seen time.Time) error {
	what := fmt.Sprintf("keep machine %d's link", id)
	lists, err := jsonColumns(addresses)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return execOne(ctx, s.db, what,
		`UPDATE machines SET addresses = ?, route = ?, afm_version = ?, pack_version = ?, last_seen = ? WHERE id = ?`,
		lists[0], route, afm, pack, optionalStamp(seen), id)
}

// LiveMachineLeases are the leases machine holds now, oldest first.
func (s *Store) LiveMachineLeases(ctx context.Context, machine int64) ([]MachineLease, error) {
	return queryAll(ctx, s.db, fmt.Sprintf("list machine %d's live leases", machine), scanMachineLease,
		`SELECT `+machineLeaseColumns+` FROM machine_leases WHERE machine_id = ? AND revoked_at = '' ORDER BY granted_at, rowid`, machine)
}
