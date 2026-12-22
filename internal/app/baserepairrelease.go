package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

var _ api.RepairReleaser = (*backend)(nil)

// EventRepairReleased records an operator's afm repair release: who let a
// repo's tickets stop waiting for its red base's fix, and why. Its body is
// a releaseBody, on the merged ticket in the repair's run.
const EventRepairReleased = "base_repair_released"

// repairRelease is who released a repair's wait, and why.
type repairRelease struct {
	By     string `json:"by"`
	Reason string `json:"reason"`
}

// releaseBody is the release event: the repair it released and who did.
type releaseBody struct {
	Repo string `json:"repo"`
	Base string `json:"base"`
	Fix  string `json:"fix"`
	repairRelease
}

// ReleaseRepair lets repo's tickets start while its base is red, for an
// operator who knows its fix cannot come from afm, such as a gate no
// ticket can turn green. The repair stays open, and ends once the base is
// green, as any does.
func (b *backend) ReleaseRepair(ctx context.Context, repo string, o api.RepairReleaseOptions) (api.RepairReleaseResult, error) {
	reps, err := readRepairs(ctx, b.st)
	if err != nil {
		return api.RepairReleaseResult{}, err
	}
	var open []baseRepair
	for _, rep := range reps {
		if !rep.Ended && strings.EqualFold(rep.Repo, repo) {
			open = append(open, rep)
		}
	}
	if len(open) == 0 {
		return api.RepairReleaseResult{}, fmt.Errorf("no repair of a red base is under way in %s: %w", repo, api.ErrNotFound)
	}
	var res api.RepairReleaseResult
	for _, rep := range open {
		if rep.Fix == "" || rep.Released != nil {
			continue
		}
		if err := b.release(ctx, rep, repairRelease{By: o.By, Reason: o.Reason}); err != nil {
			return api.RepairReleaseResult{}, err
		}
		if res.Repo == "" {
			res = api.RepairReleaseResult{Repo: rep.Repo, Base: rep.Base, Fix: rep.Fix, By: o.By, Reason: o.Reason}
		}
	}
	if res.Repo == "" {
		return api.RepairReleaseResult{}, fmt.Errorf("no ticket in %s waits for a fix of its red base: %w", repo, api.ErrConflict)
	}
	return res, nil
}

// release records r on rep, and the event naming who released it and why.
func (b *backend) release(ctx context.Context, rep baseRepair, r repairRelease) error {
	body, err := json.Marshal(releaseBody{Repo: rep.Repo, Base: rep.Base, Fix: rep.Fix, repairRelease: r})
	if err != nil {
		return fmt.Errorf("record the release of %s: %w", rep.Repo, err)
	}
	rep.Released = &r
	b.cfg.Log.Info("released a repo's wait for its red base's fix", "repo", rep.Repo, "base", rep.Base, "fix", rep.Fix, "by", r.By, "reason", r.Reason)
	return errors.Join(b.event(ctx, rep.RunID, EventRepairReleased, rep.Ticket, string(body)), b.record(ctx, rep))
}
