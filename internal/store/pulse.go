package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// pulseSQL reads, in one statement, a summary of every record Home and the
// epics' pages are built from. Each part only grows or changes when its
// table does, so the summary differs whenever any of them moves. Tables
// that can grow long are summed up by count and newest stamp rather than
// listed.
const pulseSQL = `SELECT
	(SELECT COALESCE(MAX(id), 0) FROM events),
	(SELECT COALESCE(MAX(id), 0) FROM intake_events),
	(SELECT COALESCE(group_concat(id || ':' || state, ','), '') FROM runs),
	(SELECT COUNT(*) || ':' || COALESCE(MAX(updated_at), '') || ':' ||
		COALESCE(SUM(length(state) + length(waits) + pr), 0) FROM tickets),
	(SELECT COALESCE(group_concat(id || ':' || stage || ':' || stage_at || ':' || length(stage_error), ','), '') FROM intake_docs),
	(SELECT COALESCE(group_concat(state || ticket, ','), '') FROM intake_drafts),
	(SELECT COALESCE(group_concat(state, ','), '') FROM intake_proposals),
	(SELECT COALESCE(group_concat(id || ':' || read_at || ':' || checked_at || ':' || length(error) || ':' || stopped_at, ','), '') FROM intake_follows),
	(SELECT COUNT(*) || ':' || COALESCE(SUM(state = 'open'), 0) || ':' || COALESCE(MAX(applied_at), '') FROM person_decisions),
	(SELECT COUNT(*) || ':' || COALESCE(MAX(approved_at), '') FROM plans),
	(SELECT COUNT(*) || ':' || COALESCE(MAX(since), '') || ':' || COALESCE(group_concat(kind, ','), '') FROM pr_waits)`

// Pulse is a fingerprint of what Home shows: it differs whenever a run, a
// ticket, an intake, a draft, a question, a plan or a followed document
// moves, and holds still while none does. It is cheap enough to read every
// second, so a page can be told to read Home again only when it changed.
func (s *Store) Pulse(ctx context.Context) (string, error) {
	parts := make([]string, 11)
	ptrs := make([]any, len(parts))
	for i := range parts {
		ptrs[i] = &parts[i]
	}
	if err := s.db.QueryRowContext(ctx, pulseSQL).Scan(ptrs...); err != nil {
		return "", fmt.Errorf("read the pulse of what home shows: %w", err)
	}
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
