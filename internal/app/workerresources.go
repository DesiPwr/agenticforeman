package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/capacity"
	"github.com/DesiPwr/agenticforeman/internal/disk"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// ResourceRetention is how long a worker's figures and reports are kept.
const ResourceRetention = 7 * 24 * time.Hour

// The options of a slot suggestion.
const (
	optionAccept  = "accept"
	optionDismiss = "dismiss"
)

// workerLimits are the limits a worker's figures are held to: afm's own
// machine's defaults, for its CPUs and its platform goos, with each stack
// planned at its largest measured stack when that is larger, as the
// conductor plans its own. An unknown goos ("") has no CPU idle floor, so
// the load cap holds.
func workerLimits(goos string, cpus int, stackPeak int64) capacity.Limits {
	l := capacity.Limits{}.WithDefaults(max(cpus, 1))
	l.CPUIdleFloor, _ = capacity.IdleFloor(goos, 0, false, 0)
	l.StackMemory = max(l.StackMemory, stackPeak)
	return l
}

// reportedLimits are the limits a worker's report is held to on the
// conductor, by the worker's platform and not the conductor's, its largest
// stack in the report standing for its peak.
func reportedLimits(r *workerproto.Resources) capacity.Limits {
	largest := 0
	for _, s := range r.Stacks {
		largest = max(largest, s.MemoryMB)
	}
	return workerLimits(r.OS, r.CPUs, int64(largest)<<20)
}

// reporting says whether a machine in state may report: one a person
// approved and has not removed.
func reporting(state string) bool {
	return !slices.Contains([]string{store.MachineAsked, store.MachineDeclined, store.MachineRemoved}, state)
}

// ReportResources keeps a worker's report: its figures as the
// machine's figure history and the whole report beside them, history older
// than the retention pruned; it raises or clears the machine's alerts and
// suggests a change to its approved slots once its affordable number has
// stayed above or below them for a day.
func (b *backend) ReportResources(ctx context.Context, name string, r *workerproto.Resources) error {
	m, err := b.st.MachineByName(ctx, name)
	if err != nil {
		return apiErr(err)
	}
	if !reporting(m.State) {
		return fmt.Errorf("%w: machine %s is %s, so it may not report", api.ErrConflict, name, m.State)
	}
	if err := b.keepReport(ctx, m, r); err != nil {
		return err
	}
	if err := b.tidyFigures(ctx, minTime(r.At, b.now())); err != nil {
		return err
	}
	if err := b.alertOn(ctx, m, r); err != nil {
		return err
	}
	return b.suggestSlots(ctx, m, r.At)
}

// thinEvery is how often reports tidy every machine's figure history: one
// sweep serves all workers, so many of them reporting every 30 seconds do
// not each sweep it.
const thinEvery = 10 * time.Minute

// figureTidy is when the figure history was last tidied, and when each
// machine's slots were last weighed for a suggestion, which reads a day
// of its reports: both are done at most every thinEvery, not on each of
// many workers' reports.
type figureTidy struct {
	mu        sync.Mutex
	last      time.Time
	suggested map[int64]time.Time
}

// due says whether a tidy is due at now, and if so takes it.
func (t *figureTidy) due(now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !tidyDue(t.last, now) {
		return false
	}
	t.last = now
	return true
}

// suggestDue says whether machine's slots are due to be weighed at now,
// and if so takes it.
func (t *figureTidy) suggestDue(machine int64, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !tidyDue(t.suggested[machine], now) {
		return false
	}
	if t.suggested == nil {
		t.suggested = map[int64]time.Time{}
	}
	t.suggested[machine] = now
	return true
}

// tidyDue is whether thinEvery has passed since last, or last is unset or
// later than now (a clock set back).
func tidyDue(last, now time.Time) bool {
	return last.IsZero() || now.Before(last) || now.Sub(last) >= thinEvery
}

// tidyFigures, when due at now, drops figures and reports past the
// retention and thins those past the operator's full-detail window to one
// a machine an hour.
func (b *backend) tidyFigures(ctx context.Context, now time.Time) error {
	if !b.figureTidy.due(now) {
		return nil
	}
	before := now.Add(-ResourceRetention)
	if _, err := b.st.PruneMachineFigures(ctx, before); err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	if _, err := b.st.PruneMachineResources(ctx, before); err != nil {
		return err //nolint:wrapcheck // as above
	}
	set, err := b.st.WorkerSettings(ctx)
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	window := now.Add(-time.Duration(set.FiguresHours) * time.Hour)
	if _, err := b.st.ThinMachineFigures(ctx, window); err != nil {
		return err //nolint:wrapcheck // as above
	}
	_, err = b.st.ThinMachineResources(ctx, window)
	return err //nolint:wrapcheck // as above
}

// FiguresWindow is how many hours worker figures stay at full detail.
func (b *backend) FiguresWindow(ctx context.Context) (api.FiguresWindow, error) {
	set, err := b.st.WorkerSettings(ctx)
	if err != nil {
		return api.FiguresWindow{}, err //nolint:wrapcheck // store errors say what failed
	}
	return api.FiguresWindow{Hours: set.FiguresHours, MaxHours: store.MaxFiguresHours, KeptDays: int(ResourceRetention / (24 * time.Hour))}, nil
}

// SetFiguresWindow keeps how many hours worker figures stay at full
// detail; the next tidy thins by it.
func (b *backend) SetFiguresWindow(ctx context.Context, hours int, _ string) (api.FiguresWindow, error) {
	if hours < 1 || hours > store.MaxFiguresHours {
		return api.FiguresWindow{}, fmt.Errorf("%w: worker figures stay at full detail for 1 to %d hours, not %d", api.ErrInvalid, store.MaxFiguresHours, hours)
	}
	if err := b.st.SetFiguresHours(ctx, hours); err != nil {
		return api.FiguresWindow{}, err //nolint:wrapcheck // store errors say what failed
	}
	return b.FiguresWindow(ctx)
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (b *backend) keepReport(ctx context.Context, m store.Machine, r *workerproto.Resources) error {
	f := workerproto.FiguresOf(r)
	if _, err := b.st.AddMachineFigures(ctx, store.MachineFigures{MachineID: m.ID, At: f.At, SlotsBusy: f.SlotsBusy, Load: f.Load,
		MemoryFreeMB: f.MemoryFreeMB, DiskFreeMB: f.DiskFreeMB, Usage: f.Usage, RoundTripMS: f.RoundTripMS}); err != nil {
		return err //nolint:wrapcheck // store errors say what failed
	}
	body, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("keep machine %s's report: %w", m.Name, err)
	}
	return b.st.AddMachineResources(ctx, store.MachineResources{MachineID: m.ID, At: r.At, Body: string(body)}) //nolint:wrapcheck // as above
}

// alertOn raises an alert for each figure of r under its limit and clears
// those that recovered.
func (b *backend) alertOn(ctx context.Context, m store.Machine, r *workerproto.Resources) error {
	low := map[string]bool{}
	for _, a := range reportedLimits(r).Alerts(r, disk.Limits{}) {
		low[a.Figure] = true
		if _, err := b.st.RaiseMachineAlert(ctx, store.MachineAlert{MachineID: m.ID, Figure: a.Figure, Text: a.Text}); err != nil {
			return err //nolint:wrapcheck // store errors say what failed
		}
	}
	for _, figure := range []string{capacity.AlertDisk, capacity.AlertMemory, capacity.AlertDocker} {
		if low[figure] {
			continue
		}
		if _, err := b.st.ClearMachineAlert(ctx, m.ID, figure); err != nil {
			return err //nolint:wrapcheck // as above
		}
	}
	return nil
}

// suggestSlots raises a suggestion when what m afforded stayed above or
// below its approved slots over the last day up to now. Only reports since
// the operator last answered one count, so an answer, a dismissal above
// all, holds until a fresh day says the same again.
func (b *backend) suggestSlots(ctx context.Context, m store.Machine, now time.Time) error {
	// A day's figures held or not do not change in ten minutes.
	if !b.figureTidy.suggestDue(m.ID, now) {
		return nil
	}
	since := now.Add(-capacity.SuggestWindow - time.Hour)
	answered, err := b.st.LastMachineSuggestionAnswer(ctx, m.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return err //nolint:wrapcheck // store errors say what failed
	case answered.After(since):
		since = answered
	}
	reports, err := b.st.ListMachineResources(ctx, m.ID, since)
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	points := make([]capacity.SlotPoint, 0, len(reports))
	for _, rep := range reports {
		r, err := readReport(rep)
		if err != nil {
			return err
		}
		points = append(points, capacity.SlotPoint{At: rep.At, Affordable: r.Affordable})
	}
	s, ok := capacity.SuggestSlots(points, m.SlotsAllowed, now, capacity.SuggestWindow)
	if !ok {
		return nil
	}
	_, _, err = b.st.RaiseMachineSuggestion(ctx, store.MachineSuggestion{MachineID: m.ID, From: s.From, To: s.To, Why: s.Why})
	return err //nolint:wrapcheck // as above
}

func readReport(rep store.MachineResources) (*workerproto.Resources, error) {
	var r workerproto.Resources
	if err := json.Unmarshal([]byte(rep.Body), &r); err != nil {
		return nil, fmt.Errorf("read machine %d's report at %s: %w", rep.MachineID, rep.At, err)
	}
	return &r, nil
}

// latestReport is m's latest report, and false with a nil report before
// its first.
func latestReport(ctx context.Context, st *store.Store, m store.Machine) (*workerproto.Resources, bool, error) {
	rep, err := st.LatestMachineResources(ctx, m.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err //nolint:wrapcheck // store errors say what failed
	}
	r, err := readReport(rep)
	return r, err == nil, err
}

// WorkerResources is every machine not removed, by name, with its latest
// figures, what it affords beside what was approved, and whether the
// usual checks hold it.
func (b *backend) WorkerResources(ctx context.Context) ([]api.WorkerResources, error) {
	ms, err := b.st.ListMachines(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	out := []api.WorkerResources{}
	for _, m := range ms {
		if m.State == store.MachineRemoved {
			continue
		}
		// No report yet is a nil one: the row says it has no figures.
		latest, _, err := latestReport(ctx, b.st, m)
		if err != nil {
			return nil, err
		}
		out = append(out, workerRowOf(m, latest))
	}
	return out, nil
}

func workerRowOf(m store.Machine, latest *workerproto.Resources) api.WorkerResources {
	row := api.WorkerResources{Name: m.Name, State: m.State, Servers: m.Servers, Approved: m.SlotsAllowed, Latest: latest,
		Alerts: []capacity.Alert{}}
	if latest == nil {
		row.Held = "it has not reported its figures yet"
		return row
	}
	l := reportedLimits(latest)
	row.Affordable = latest.Affordable
	row.Slots = capacity.WorkerSlots(m.SlotsAllowed, latest.Affordable)
	row.Held = l.CheckFigures(capacity.FiguresFrom(latest, disk.Limits{}), 0).Reason
	row.Alerts = append(row.Alerts, l.Alerts(latest, disk.Limits{})...)
	return row
}

// WorkerHistory is a machine's figure history since since ago, and its
// reports over the same time.
func (b *backend) WorkerHistory(ctx context.Context, name string, since time.Duration) (api.WorkerHistory, error) {
	m, err := b.st.MachineByName(ctx, name)
	if err != nil {
		return api.WorkerHistory{}, apiErr(err)
	}
	from := b.now().Add(-since)
	figures, err := b.st.ListMachineFigures(ctx, m.ID, from)
	if err != nil {
		return api.WorkerHistory{}, err //nolint:wrapcheck // store errors say what failed
	}
	reports, err := b.st.ListMachineResources(ctx, m.ID, from)
	if err != nil {
		return api.WorkerHistory{}, err //nolint:wrapcheck // as above
	}
	h := api.WorkerHistory{Name: m.Name, Approved: m.SlotsAllowed, Figures: make([]api.MachineFigures, 0, len(figures)),
		Extras: make([]workerproto.Resources, 0, len(reports))}
	for _, f := range figures {
		h.Figures = append(h.Figures, api.MachineFigures{At: f.At, SlotsBusy: f.SlotsBusy, Load: f.Load, MemoryFreeMB: f.MemoryFreeMB,
			DiskFreeMB: f.DiskFreeMB, Usage: f.Usage, RoundTripMS: f.RoundTripMS})
	}
	for _, rep := range reports {
		r, err := readReport(rep)
		if err != nil {
			return api.WorkerHistory{}, err
		}
		h.Extras = append(h.Extras, *r)
	}
	return h, nil
}

// machineItems are the open alerts and slot suggestions of the machines
// not removed, for Needs you. A removed machine reports no more, so its
// alert could never clear, and its approval is no longer the operator's
// to change.
func (b *backend) machineItems(ctx context.Context) ([]api.InboxItem, error) {
	ms, err := b.st.ListMachines(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	names := map[int64]string{}
	for _, m := range ms {
		if m.State != store.MachineRemoved {
			names[m.ID] = m.Name
		}
	}
	alerts, err := b.st.OpenMachineAlerts(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	out := alertGroups(alerts, names)
	sugs, err := b.st.OpenMachineSuggestions(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	for _, s := range sugs {
		if _, ok := names[s.MachineID]; !ok {
			continue
		}
		since, verb := s.RaisedAt, "raising"
		if s.To < s.From {
			verb = "lowering"
		}
		out = append(out, api.InboxItem{Kind: api.InboxMachineSlots, Subject: names[s.MachineID], Since: &since,
			Text:   fmt.Sprintf("Change %s's approved slots from %d to %d? %s", names[s.MachineID], s.From, s.To, s.Why),
			Reason: fmt.Sprintf("afm suggests %s the approval; it never changes one on its own", verb)})
	}
	return out, nil
}

// alertGroups are the open alerts of the machines in names as one item per
// figure, however many workers are low on it, in the order each
// figure was first raised and since the earliest. One machine's reads as
// its alert; several are named on the first line, each one's alert below.
func alertGroups(alerts []store.MachineAlert, names map[int64]string) []api.InboxItem {
	var figures []string
	by := map[string][]store.MachineAlert{}
	for _, a := range alerts {
		if _, ok := names[a.MachineID]; !ok {
			continue
		}
		if _, seen := by[a.Figure]; !seen {
			figures = append(figures, a.Figure)
		}
		by[a.Figure] = append(by[a.Figure], a)
	}
	out := make([]api.InboxItem, 0, len(figures))
	for _, figure := range figures {
		group := by[figure]
		since := group[0].RaisedAt
		it := api.InboxItem{Kind: api.InboxMachineAlert, Subject: figure, Text: group[0].Text,
			Reason: "a worker low on " + figure + " takes no new work until it recovers"}
		if len(group) > 1 {
			machines, texts := make([]string, 0, len(group)), make([]string, 0, len(group))
			for _, a := range group {
				machines, texts = append(machines, names[a.MachineID]), append(texts, a.Text)
				if a.RaisedAt.Before(since) {
					since = a.RaisedAt
				}
			}
			it.Text = fmt.Sprintf("%d workers are low on %s: %s\n%s", len(group), figure, strings.Join(machines, ", "), strings.Join(texts, "\n"))
			it.Reason = "workers low on " + figure + " take no new work until they recover"
		}
		it.Since = &since
		out = append(out, it)
	}
	return out
}

// dressMachineItem gives a machine's feed item its title and options.
func dressMachineItem(fi *api.FeedItem, it api.InboxItem) {
	switch it.Kind {
	case api.InboxMachineAlert:
		fi.Title = firstLine(it.Text)
	case api.InboxMachineSlots:
		fi.Title = firstSentence(it.Text)
		fi.Options = []api.FeedOption{
			{ID: optionAccept, Label: "Accept", Recommended: true, Why: "the figures over the last day support it", Text: api.TextNone, Undo: true},
			{ID: optionDismiss, Label: "Dismiss", Why: "keeps the approval as it is", Text: api.TextNone, Undo: true},
		}
	}
}

func firstSentence(s string) string {
	if i := strings.Index(s, "? "); i >= 0 {
		return s[:i+1]
	}
	return s
}

// takeMachineSlots accepts or dismisses a machine's open slot suggestion.
func (b *backend) takeMachineSlots(ctx context.Context, it api.FeedItem, option, by string) (string, error) {
	name, _ := strings.CutPrefix(it.ID, api.InboxMachineSlots+":")
	m, err := b.st.MachineByName(ctx, name)
	if err != nil {
		return "", apiErr(err)
	}
	if m.State == store.MachineRemoved {
		return "", fmt.Errorf("%w: machine %s was removed, so its approval no longer changes", api.ErrInvalid, name)
	}
	sugs, err := b.st.OpenMachineSuggestions(ctx)
	if err != nil {
		return "", err //nolint:wrapcheck // store errors say what failed
	}
	i := slices.IndexFunc(sugs, func(s store.MachineSuggestion) bool { return s.MachineID == m.ID })
	if i < 0 {
		return "", fmt.Errorf("%w: machine %s has no open slot suggestion", api.ErrNotFound, name)
	}
	s := sugs[i]
	switch option {
	case optionAccept:
		m.SlotsAllowed = s.To
		if err := b.st.UpdateMachine(ctx, m); err != nil {
			return "", err //nolint:wrapcheck // as above
		}
		if _, err := b.st.AddMachineHistory(ctx, store.MachineHistory{MachineID: m.ID, By: by, What: "slots",
			Detail: fmt.Sprintf("approved slots from %d to %d, as afm suggested: %s", s.From, s.To, s.Why)}); err != nil {
			return "", err //nolint:wrapcheck // as above
		}
	case optionDismiss:
	default:
		return "", fmt.Errorf("%w: a slot suggestion takes accept or dismiss, not %q", api.ErrInvalid, option)
	}
	if err := b.st.AnswerMachineSuggestion(ctx, s.ID, option); err != nil {
		return "", err //nolint:wrapcheck // as above
	}
	if option == optionAccept {
		return fmt.Sprintf("approved %s for %d slots", name, s.To), nil
	}
	return fmt.Sprintf("kept %s's approval at %d slots", name, s.From), nil
}

// workerServer is the name worker machines know this server by, as its
// worker side names it: its servers.toml name, or unnamedServer.
func (b *backend) workerServer() string {
	return cmp.Or(b.cfg.ServerName, unnamedServer)
}

// onlineWorkerSlots are the slots of the online workers serving server,
// each the lower of what was approved and what it affords now.
func (b *backend) onlineWorkerSlots(ctx context.Context, server string) (int, error) {
	return onlineWorkerSlots(ctx, b.st, server)
}

// onlineWorkerSlots are the slots of st's online workers serving server.
// The plan view and afm plan's printed plan both count by it.
func onlineWorkerSlots(ctx context.Context, st *store.Store, server string) (int, error) {
	ms, err := st.ListMachines(ctx)
	if err != nil {
		return 0, err //nolint:wrapcheck // store errors say what failed
	}
	total := 0
	for _, m := range ms {
		if m.State != store.MachineOnline || !m.Serves(server) {
			continue
		}
		// One with no report yet affords nothing, so adds no slots.
		latest, _, err := latestReport(ctx, st, m)
		if err != nil {
			return 0, err
		}
		total += workerRowOf(m, latest).Slots
	}
	return total, nil
}
