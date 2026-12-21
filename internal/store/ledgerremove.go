package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// TicketClauses are the clauses the ledger records ticket carrying, in
// clause order; none when it carries none.
func (s *Store) TicketClauses(ctx context.Context, ticket string) ([]string, error) {
	return queryAll(ctx, s.db, "find the clauses "+ticket+" carries", func(sc scanner) (string, error) {
		var c string
		err := sc.Scan(&c)
		return c, err //nolint:wrapcheck // queryAll wraps
	}, `SELECT clause_id FROM intake_ledger WHERE ticket = ? AND state = ? ORDER BY clause_id`, ticket, LedgerCarried)
}

// RemoveCarrier takes ticket off clause's carriers, in one transaction:
// its ledger entry, and the clause from the draft that became the ticket,
// which would otherwise still carry it. A clause left with no carrier is
// uncarried again. A ticket that does not carry the clause wraps
// ErrNotFound and changes nothing.
func (s *Store) RemoveCarrier(ctx context.Context, clause, ticket string) error {
	what := fmt.Sprintf("take %s off %s's carriers", ticket, clause)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	defer tx.Rollback() //nolint:errcheck // a no-op once committed
	res, err := tx.ExecContext(ctx, `DELETE FROM intake_ledger WHERE clause_id = ? AND ticket = ? AND state = ?`, clause, ticket, LedgerCarried)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	drafts, err := dropDraftClause(ctx, tx, clause, ticket)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n == 0 && drafts == 0 {
		return fmt.Errorf("%s: %s does not carry it: %w", what, ticket, ErrNotFound)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// dropDraftClause takes clause off every draft created as ticket, in the
// intake that has the clause, and says how many it changed.
func dropDraftClause(ctx context.Context, tx *sql.Tx, clause, ticket string) (int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT d.doc_id, d.draft_id, d.clauses FROM intake_drafts d
		JOIN intake_clauses c ON c.doc_id = d.doc_id WHERE c.clause_id = ? AND d.ticket = ?`, clause, ticket)
	if err != nil {
		return 0, fmt.Errorf("read the drafts created as %s: %w", ticket, err)
	}
	type draft struct {
		doc     int64
		id, raw string
	}
	var ds []draft
	for rows.Next() {
		var d draft
		if err := rows.Scan(&d.doc, &d.id, &d.raw); err != nil {
			return 0, fmt.Errorf("read a draft created as %s: %w", ticket, errors.Join(err, rows.Close()))
		}
		ds = append(ds, d)
	}
	if err := rows.Close(); err != nil {
		return 0, fmt.Errorf("read the drafts created as %s: %w", ticket, err)
	}
	changed := 0
	for _, d := range ds {
		var clauses []string
		if err := json.Unmarshal([]byte(d.raw), &clauses); err != nil {
			return 0, fmt.Errorf("read draft %s's clauses: %w", d.id, err)
		}
		if !slices.Contains(clauses, clause) {
			continue
		}
		list, err := json.Marshal(nonNilList(slices.DeleteFunc(clauses, func(c string) bool { return c == clause })))
		if err != nil {
			return 0, fmt.Errorf("write draft %s's clauses: %w", d.id, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE intake_drafts SET clauses = ? WHERE doc_id = ? AND draft_id = ?`, string(list), d.doc, d.id); err != nil {
			return 0, fmt.Errorf("write draft %s's clauses: %w", d.id, err)
		}
		changed++
	}
	return changed, nil
}
