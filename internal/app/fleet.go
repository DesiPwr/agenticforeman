package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/fleet"
	"github.com/DesiPwr/agenticforeman/internal/scheduler"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// startFleet starts this server's watch over its worker machines
// until ctx ends: a machine silent past the timeout is marked
// offline and its work taken back through reclaim, the desk, whose build
// waiting on it then places the ticket again and records where it went.
func startFleet(ctx context.Context, o cli.ServeOptions, st *store.Store, reclaim fleet.Reclaimer, log *slog.Logger) *fleet.Watcher {
	w := fleet.New(fleet.Config{Store: st, Reclaim: reclaim, Timeout: o.WorkerTimeout, Log: log})
	go w.Run(ctx)
	return w
}

// fleetAPI is the watch as the API serves it, saying where each ticket
// taken back builds now.
func fleetAPI(w *fleet.Watcher, st *store.Store) fleet.API {
	return fleet.API{W: w, Where: movedTo(st)}
}

// movedTo reads where a ticket taken back from a worker builds now: its
// latest ticket_moved event in its run, "" before it has one.
func movedTo(st *store.Store) fleet.Where {
	return func(ctx context.Context, run int64, ticket string) string {
		e, err := st.LastSubjectEvent(ctx, run, ticket, scheduler.EventMoved)
		if err != nil {
			return ""
		}
		var b scheduler.MovedBody
		if json.Unmarshal([]byte(e.Body), &b) != nil {
			return ""
		}
		return b.To
	}
}

// presenceItems are the Needs you items about worker machines' presence:
// one for each machine offline, saying since when and what happened to
// its work, and one for each paused once its self-test found the cause.
// None on a server with no watch. A machine's resource alerts and slot
// suggestions are machineItems.
func (b *backend) presenceItems(ctx context.Context) ([]api.InboxItem, error) {
	if b.fleet == nil {
		return nil, nil
	}
	ns, err := b.fleet.Notices(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the watch says what it read
	}
	return presenceGroups(ns), nil
}

// presenceGroups are the notices as Needs you items, one per kind however
// many workers it is about: one machine's reads as it always
// did, several are named on its first line, each with its own why and
// work below. Every item of a kind has one id, so it stays put as machines
// join or leave it.
func presenceGroups(ns []fleet.Notice) []api.InboxItem {
	var out []api.InboxItem
	for _, kind := range []string{fleet.NoticeOffline, fleet.NoticePaused} {
		var group []fleet.Notice
		for _, n := range ns {
			if n.Kind == kind {
				group = append(group, n)
			}
		}
		switch len(group) {
		case 0:
		case 1:
			out = append(out, machineItem(group[0]))
		default:
			out = append(out, groupItem(group))
		}
	}
	for i := range out {
		out[i].Subject = presenceSubject
	}
	return out
}

// presenceSubject names the one item of each presence kind.
const presenceSubject = "workers"

// groupItem is several machines' notices of one kind as one item, since
// the earliest of them.
func groupItem(group []fleet.Notice) api.InboxItem {
	first := machineItem(group[0])
	names := make([]string, 0, len(group))
	since := group[0].Since
	for _, n := range group {
		names = append(names, n.Machine)
		if n.Since.Before(since) {
			since = n.Since
		}
	}
	state, reason := "offline", "their tickets build elsewhere; each gets work again when it checks in"
	if group[0].Kind == fleet.NoticePaused {
		state, reason = "paused", "each resumes on its own once its self-test passes"
	}
	lines := []string{fmt.Sprintf("%d workers are %s: %s", len(group), state, strings.Join(names, ", "))}
	for _, n := range group {
		lines = append(lines, n.Machine+": "+n.Why)
		if !n.LastSeen.IsZero() {
			lines = append(lines, n.Machine+" last checked in: "+n.LastSeen.Local().Format("2 Jan 15:04"))
		}
		if len(n.Tickets) > 0 {
			lines = append(lines, fmt.Sprintf("%s's tickets taken back to build elsewhere: %s", n.Machine, strings.Join(n.Tickets, ", ")))
		}
	}
	first.Text, first.Reason, first.Since = strings.Join(lines, "\n"), reason, &since
	return first
}

// machineItem is a notice as an inbox item: its title the first line of
// its text, then why and the tickets taken back.
func machineItem(n fleet.Notice) api.InboxItem {
	since := n.Since
	it := api.InboxItem{Kind: api.InboxMachineOffline, Subject: n.Machine, Since: &since}
	title, reason := n.Machine+" is offline", "its tickets build elsewhere; it gets work again when it checks in"
	if n.Kind == fleet.NoticePaused {
		it.Kind = api.InboxMachinePaused
		title, reason = n.Machine+" is paused", "it resumes on its own once its self-test passes"
	}
	it.Reason = reason
	lines := []string{title, "Why: " + n.Why}
	if !n.LastSeen.IsZero() {
		lines = append(lines, "Last checked in: "+n.LastSeen.Local().Format("2 Jan 15:04"))
	}
	if len(n.Tickets) > 0 {
		lines = append(lines, fmt.Sprintf("Taken back to build elsewhere: %s", strings.Join(n.Tickets, ", ")))
	}
	it.Text = strings.Join(lines, "\n")
	return it
}
