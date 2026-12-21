package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventQABounceStatus is written to a bounce's run when a sweep reads its
// ticket's tracker status as past QA's bounce, or back in it. Its body is
// a qaBounceStatus. Home shows the bounce while the newest says not past.
const EventQABounceStatus = "qa_bounce_status"

// qaBounceStatus is a sweep's reading of a bounced ticket's tracker status.
type qaBounceStatus struct {
	Resume int64  `json:"resume"`
	Status string `json:"status"`
	Past   bool   `json:"past"`
}

// closedStatus is a tracker status a ticket ends in, such as Done or Closed.
var closedStatus = regexp.MustCompile(`(?i)\b(done|closed|resolved|released)\b`)

// pastQA reports whether status is Ready for QA or later: the pack's done
// status, a status a tester works in other than QA failed, or one a ticket
// ends in. afm's ready, building and review statuses are not.
func pastQA(status, done, failed string) bool {
	switch {
	case status == "", strings.EqualFold(status, failed):
		return false
	case strings.EqualFold(status, done):
		return true
	case qaStatus.MatchString(status):
		return !strings.Contains(strings.ToLower(status), "fail")
	}
	return closedStatus.MatchString(status)
}

// noticeQAPassed reads the tracker status of every ticket QA sent back that
// no run took up yet, and records when it moves past QA's bounce, as when
// the finding was fixed outside afm, or back. It only reads the tracker,
// every such ticket in one batched read.
func (b *backend) noticeQAPassed(ctx context.Context) error {
	failed := b.cfg.Pack.Statuses.QAFailed
	if failed == "" {
		return nil
	}
	waiting, err := b.waitingBounces(ctx)
	if err != nil || len(waiting) == 0 {
		return err
	}
	tr, err := b.cfg.Bounces()
	if err != nil {
		return fmt.Errorf("open the tracker to read bounced tickets: %w", err)
	}
	keys := make([]string, len(waiting))
	for i, r := range waiting {
		keys[i] = r.TicketKey
	}
	statuses, err := b.trackerStatuses(ctx, tr, keys)
	if err != nil {
		return fmt.Errorf("read bounced tickets: %w", err)
	}
	var errs []error
	for _, r := range waiting {
		status, ok := statuses[r.TicketKey]
		if !ok {
			errs = append(errs, fmt.Errorf("%s in run %d: the tracker cannot read it", r.TicketKey, r.RunID))
			continue
		}
		if err := b.recordBounceStatus(ctx, r, status, failed); err != nil {
			errs = append(errs, fmt.Errorf("%s in run %d: %w", r.TicketKey, r.RunID, err))
		}
	}
	return errors.Join(errs...)
}

// waitingBounces is each ticket's newest bounce no run took up yet.
func (b *backend) waitingBounces(ctx context.Context) ([]store.Resume, error) {
	newest, err := b.newestTickets(ctx)
	if err != nil {
		return nil, err
	}
	var waiting []store.Resume
	for _, d := range newest {
		r, ok, err := b.waitingBounce(ctx, d.ticket.Key)
		if err != nil {
			return nil, err
		}
		if ok {
			waiting = append(waiting, r)
		}
	}
	return waiting, nil
}

// waitingBounce is the ticket's newest bounce no run took up yet.
func (b *backend) waitingBounce(ctx context.Context, key string) (store.Resume, bool, error) {
	rs, err := b.st.ListResumes(ctx, key)
	if err != nil {
		return store.Resume{}, false, err //nolint:wrapcheck // the store says what it was doing
	}
	for _, r := range slices.Backward(rs) {
		if r.Round > 0 && r.TakenBy == 0 {
			return r, true, nil
		}
	}
	return store.Resume{}, false, nil
}

// recordBounceStatus records r's ticket's tracker status when whether it
// is past QA differs from the last reading.
func (b *backend) recordBounceStatus(ctx context.Context, r store.Resume, status, failed string) error {
	past := pastQA(status, b.cfg.Pack.Statuses.Done, failed)
	last, err := b.bouncePast(ctx, r)
	if err != nil || last == past {
		return err
	}
	body, err := json.Marshal(qaBounceStatus{Resume: r.ID, Status: status, Past: past})
	if err != nil {
		return fmt.Errorf("record its status: %w", err)
	}
	b.cfg.Log.Info("a ticket QA sent back changed status", "run", r.RunID, "ticket", r.TicketKey, "status", status, "past", past)
	return b.event(ctx, r.RunID, EventQABounceStatus, r.TicketKey, string(body))
}

// bouncePast reports whether the newest reading of r's ticket said it was
// past QA; false when none did.
func (b *backend) bouncePast(ctx context.Context, r store.Resume) (bool, error) {
	evs, err := b.st.ListSubjectEvents(ctx, r.RunID, r.TicketKey, EventQABounceStatus)
	if err != nil {
		return false, err //nolint:wrapcheck // the store says what it was doing
	}
	for _, e := range slices.Backward(evs) {
		var s qaBounceStatus
		if json.Unmarshal([]byte(e.Body), &s) == nil && s.Resume == r.ID {
			return s.Past, nil
		}
	}
	return false, nil
}
