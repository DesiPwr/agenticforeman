package scheduler

import (
	"context"
	"encoding/json"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// EventBaseMerged is written for each merge of the base into a ticket's
// branch during a base update. The body is a BaseMerge.
const EventBaseMerged = "base_merged"

// BaseMergeEventKinds are the base merge event kinds, for reading a
// ticket's base merges.
var BaseMergeEventKinds = []string{EventBaseMerged}

// EventBaseNotMerged is written when a ticket continued after a restart is
// left without a base merge: the base moved, but a dry merge of it was
// clean. The body is a BaseNotMerged.
const EventBaseNotMerged = "base_not_merged"

// BaseNotMerged is a base afm chose not to merge into a ticket's branch,
// and why.
type BaseNotMerged struct {
	Base   string `json:"base"`
	Reason string `json:"reason"`
}

// BaseMerge is one merge of the base into a ticket's branch. Merge counts
// the merges within one update from 1: a base that moved again while the
// update ran is merged again, up to maxBaseMerges times. Reviewed says the
// review gate ran on it; a clean merge that changed no file is not reviewed.
type BaseMerge struct {
	Merge     int       `json:"merge"`
	Base      string    `json:"base"`
	Conflicts []string  `json:"conflicts,omitempty"`
	Files     []string  `json:"files,omitempty"`
	Reviewed  bool      `json:"reviewed"`
	Reason    string    `json:"reason,omitempty"`
	At        time.Time `json:"at"`
}

// BaseMerges reads a ticket's base merge events, oldest first.
func BaseMerges(evs []store.Event) []BaseMerge {
	var out []BaseMerge
	for _, e := range evs {
		if e.Kind != EventBaseMerged {
			continue
		}
		var m BaseMerge
		if err := json.Unmarshal([]byte(e.Body), &m); err != nil {
			continue
		}
		m.At = e.CreatedAt
		out = append(out, m)
	}
	return out
}

func (s *Scheduler) baseMergeEvent(ctx context.Context, key string, m BaseMerge) {
	body, err := json.Marshal(m)
	if err == nil {
		_, err = s.d.Store.AppendEvent(context.WithoutCancel(ctx), store.Event{RunID: s.cfg.RunID, Kind: EventBaseMerged, Subject: key, Body: string(body)})
	}
	if err != nil {
		s.log.Warn("record base merge", "ticket", key, "err", err)
	}
}

func (s *Scheduler) baseNotMergedEvent(ctx context.Context, key string, b BaseNotMerged) {
	body, err := json.Marshal(b)
	if err == nil {
		_, err = s.d.Store.AppendEvent(context.WithoutCancel(ctx), store.Event{RunID: s.cfg.RunID, Kind: EventBaseNotMerged, Subject: key, Body: string(body)})
	}
	if err != nil {
		s.log.Warn("record base not merged", "ticket", key, "err", err)
	}
}
