package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/DesiPwr/agenticforeman/internal/decision"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// A request's BlockedBy names the tickets that block the one it files: a
// tracker key, or the decision number of an earlier request whose ticket
// may not be filed yet, as a consumer's request names its producer's

// linkBlockers links filed, the ticket r filed, as blocked by each ticket
// r names; a request named whose ticket is not filed yet is linked when it
// is (see linkConsumers). A split's link to its source is made once, as
// its order says, when its criterion moves (splitLinkOf): a source named
// among its blockers is not linked here.
func (s *Scheduler) linkBlockers(ctx context.Context, c creator, r decision.Request, filed string) error {
	var errs []error
	for _, b := range r.BlockedBy {
		if splitsOff(r) && b == r.Ticket {
			continue
		}
		from := b
		if id, err := strconv.ParseInt(b, 10, 64); err == nil {
			if from = s.requestFiled(ctx, id); from == "" {
				continue
			}
		}
		errs = append(errs, c.Link(ctx, from, filed, tracker.LinkBlocks))
	}
	return errors.Join(errs...)
}

// linkConsumers links filed, the ticket request id filed, as blocking each
// ticket already filed for a request that names id among its blockers.
func (s *Scheduler) linkConsumers(ctx context.Context, c creator, id int64, filed string) error {
	evs, err := s.d.Store.ListKindEvents(ctx, s.cfg.RunID, decision.EventRequestFiled)
	if err != nil {
		return fmt.Errorf("read the run's ticket requests: %w", err)
	}
	named := strconv.FormatInt(id, 10)
	var errs []error
	for _, e := range evs {
		var r decision.Request
		if json.Unmarshal([]byte(e.Body), &r) != nil || r.Decision == id || !slices.Contains(r.BlockedBy, named) {
			continue
		}
		if consumer := s.requestFiled(ctx, r.Decision); consumer != "" {
			errs = append(errs, c.Link(ctx, filed, consumer, tracker.LinkBlocks))
		}
	}
	return errors.Join(errs...)
}
