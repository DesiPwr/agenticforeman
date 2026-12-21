package app

import (
	"context"
	"log/slog"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
)

// workEpics are the epics' cards, as Home has them: stage, Now and Next,
// and progress, the tracker's built of created when afm read them, else
// the board's done of its tickets. Home failing leaves the cards out
// rather than the whole screen: the board still says what builds.
func (b *backend) workEpics(ctx context.Context, tickets []api.WorkTicket) []api.WorkEpic {
	h, err := b.Home(ctx)
	if err != nil {
		slog.WarnContext(ctx, "the Work screen could not read the epics", "err", err)
		return nil
	}
	out := make([]api.WorkEpic, 0, len(h.Epics))
	for _, e := range h.Epics {
		we := api.WorkEpic{Epic: e.Epic, Name: e.Name, Stage: e.Stage, Done: e.Built, Total: e.Created,
			Now: e.Activity.Now, Next: e.Activity.Next, Runs: e.Runs}
		if we.Total == 0 {
			we.Done, we.Total = boardProgress(e.Epic, tickets)
		}
		out = append(out, we)
	}
	return out
}

// boardProgress is how many of an epic's tickets on the board are done,
// and how many there are.
func boardProgress(epic string, tickets []api.WorkTicket) (done, total int) {
	for _, t := range tickets {
		if t.Epic != epic {
			continue
		}
		total++
		done += oneIf(t.Stage == scheduler.StateDone)
	}
	return done, total
}
