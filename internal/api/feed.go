package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// The inbox kinds the feed adds: a ticket in a repo no kept
// project holds, and a running run that starts no new ticket while plan
// usage is over its limit.
const (
	InboxUnplaced   = "unplaced"
	InboxUsageLimit = "usage_limit"
)

// The feed's own kinds, which no inbox has: a failing setup check and a
// named server that does not answer.
const (
	FeedSetup      = "setup"
	FeedConnection = "connection"
)

// What an option takes as typed text.
const (
	TextNone     = ""
	TextOptional = "optional"
	TextRequired = "required"
)

// Where an action stands.
const (
	ActionPending = "pending"
	ActionDone    = "done"
	ActionUndone  = "undone"
	ActionFailed  = "failed"
)

// defaultUndoWindow is how long an undoable action waits to be taken.
const defaultUndoWindow = 10 * time.Second

// peerTimeout bounds one read of another server's feed: it is on this
// machine, so one that has not answered by then is not there.
const peerTimeout = 3 * time.Second

// Feed is every item needing the operator, what is merging, and what afm
// resolved itself (docs/contracts/operator-feed.md).
type Feed struct {
	Items       []FeedItem  `json:"items"`
	Merging     []FeedMerge `json:"merging"`
	Resolved    []FeedNote  `json:"resolved"`
	UndoSeconds int         `json:"undo_seconds"`
}

// FeedItem is one thing waiting on the operator.
type FeedItem struct {
	ID       string `json:"id"`
	Server   string `json:"server"`
	Kind     string `json:"kind"`
	Ticket   string `json:"ticket,omitempty"`
	Epic     string `json:"epic,omitempty"`
	Run      int64  `json:"run,omitempty"`
	PR       int    `json:"pr,omitempty"`
	URL      string `json:"url,omitempty"`
	Decision int64  `json:"decision,omitempty"`
	// Machine is the worker machine an item is about.
	Machine  string       `json:"machine,omitempty"`
	Title    string       `json:"title"`
	Why      string       `json:"why"`
	Unblocks int          `json:"unblocks"`
	Since    *time.Time   `json:"since,omitempty"`
	Details  string       `json:"details"`
	Options  []FeedOption `json:"options"`
	Typed    bool         `json:"typed"`
}

// FeedOption is one thing that can be done to an item.
type FeedOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Recommended bool   `json:"recommended,omitempty"`
	Why         string `json:"why,omitempty"`
	Text        string `json:"text"`
	Undo        bool   `json:"undo"`
}

// FeedMerge is an open pull request, or a ticket behind a lease, and what
// holds it: ready, approval, ci or order.
type FeedMerge struct {
	Server string     `json:"server"`
	Run    int64      `json:"run,omitempty"`
	Epic   string     `json:"epic,omitempty"`
	Ticket string     `json:"ticket,omitempty"`
	PR     int        `json:"pr,omitempty"`
	URL    string     `json:"url,omitempty"`
	Title  string     `json:"title,omitempty"`
	Waits  string     `json:"waits"`
	Why    string     `json:"why"`
	Since  *time.Time `json:"since,omitempty"`
}

// FeedNote is something afm resolves itself instead of raising it.
type FeedNote struct {
	Server string     `json:"server"`
	Kind   string     `json:"kind"`
	Ticket string     `json:"ticket,omitempty"`
	Text   string     `json:"text"`
	At     *time.Time `json:"at,omitempty"`
}

// FeedActRequest takes Option on Item, on Server ("" this one).
type FeedActRequest struct {
	Server string `json:"server"`
	Item   string `json:"item"`
	Option string `json:"option"`
	Text   string `json:"text,omitempty"`
	By     string `json:"by,omitempty"`
}

// FeedAction is an action as taken, or waiting out its undo window.
type FeedAction struct {
	ID        string     `json:"id"`
	Server    string     `json:"server"`
	Item      string     `json:"item"`
	Option    string     `json:"option"`
	State     string     `json:"state"`
	UndoUntil *time.Time `json:"undo_until,omitempty"`
	Result    string     `json:"result"`
}

// FeedUndoRequest undoes Action on Server ("" this one).
type FeedUndoRequest struct {
	Server string `json:"server"`
	Action string `json:"action"`
}

// FeedBackend is a Backend that lays out its own part of the feed, each
// item with its options, and takes an option now, as the CLI's own call
// for it does, saying what it did. The server orders the feed, joins the
// peers' and keeps the undo window.
type FeedBackend interface {
	Feed(ctx context.Context) (Feed, error)
	TakeFeedOption(ctx context.Context, it FeedItem, option, text, by string) (string, error)
}

// FeedPeer is another named server: its client, or why there is none.
type FeedPeer struct {
	Name   string
	Client *Client
	Err    error
}

// FeedID names an inbox item as its feed item: stable while it waits, and
// unique on its server.
func FeedID(it InboxItem) string {
	switch it.Kind {
	case InboxCriteriaEdit:
		return fmt.Sprintf("%s:%d", it.Kind, it.CriteriaEdit)
	case "decision", InboxAnswerNotApplied:
		return fmt.Sprintf("%s:%d", it.Kind, it.Decision)
	case "plan", "tracker", InboxUsageLimit:
		return fmt.Sprintf("%s:%d", it.Kind, it.RunID)
	case "question", "message":
		return fmt.Sprintf("%s:%d", it.Kind, it.Message)
	case InboxGitHubLimit:
		return it.Kind
	case InboxBaseRed, InboxBaseCancelled, InboxMachineOffline, InboxMachinePaused:
		return it.Kind + ":" + it.Subject
	case InboxUnplaced:
		return it.Kind + ":" + it.Ticket
	case InboxMachineAlert, InboxMachineSlots:
		// machine_alert:<figure>, one for every worker low on it,
		// and machine_slots:<machine>.
		return it.Kind + ":" + it.Subject
	case InboxDocument:
		return fmt.Sprintf("%s:%s:%s", it.Kind, it.Subject, textHash(it.Text))
	case InboxDisk:
		return fmt.Sprintf("%s:%d:%s", it.Kind, it.RunID, textHash(it.Text))
	}
	return fmt.Sprintf("%s:%d:%s", it.Kind, it.RunID, cmp.Or(it.Ticket, it.Subject))
}

func textHash(s string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))
	return fmt.Sprintf("%08x", h.Sum32())
}

// SortFeed orders items by how many tickets each unblocks, most first,
// then oldest first (one with no since last), then by server and id.
func SortFeed(items []FeedItem) {
	slices.SortStableFunc(items, func(x, y FeedItem) int {
		if c := cmp.Compare(y.Unblocks, x.Unblocks); c != 0 {
			return c
		}
		switch {
		case x.Since == nil && y.Since != nil:
			return 1
		case x.Since != nil && y.Since == nil:
			return -1
		case x.Since != nil && !x.Since.Equal(*y.Since):
			return x.Since.Compare(*y.Since)
		}
		return cmp.Or(strings.Compare(x.Server, y.Server), strings.Compare(x.ID, y.ID))
	})
}

func (f Feed) withLists() Feed {
	f.Items, f.Merging, f.Resolved = orEmpty(f.Items), orEmpty(f.Merging), orEmpty(f.Resolved)
	for i := range f.Items {
		f.Items[i].Options = orEmpty(f.Items[i].Options)
	}
	return f
}

// stamped is f with every entry that names no server named server.
func (f Feed) stamped(server string) Feed {
	for i := range f.Items {
		f.Items[i].Server = cmp.Or(f.Items[i].Server, server)
	}
	for i := range f.Merging {
		f.Merging[i].Server = cmp.Or(f.Merging[i].Server, server)
	}
	for i := range f.Resolved {
		f.Resolved[i].Server = cmp.Or(f.Resolved[i].Server, server)
	}
	return f
}

func (s *Server) feedRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /feed", s.feed)
	mux.HandleFunc("POST /feed/act", s.feedAct)
	mux.HandleFunc("POST /feed/undo", s.feedUndo)
}

func (s *Server) feedBackend() (FeedBackend, error) {
	fb, ok := s.b.(FeedBackend)
	if !ok {
		return nil, fmt.Errorf("this server has no operator feed: %w", ErrNotFound)
	}
	if s.cfg.Workers != nil {
		return workerFeed{FeedBackend: fb, w: s.cfg.Workers}, nil
	}
	return fb, nil
}

func (s *Server) feed(w http.ResponseWriter, r *http.Request) {
	fb, err := s.feedBackend()
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	f, err := s.localFeed(r.Context(), fb)
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	if r.URL.Query().Get("local") != "1" {
		f = s.withPeers(r.Context(), f)
	}
	SortFeed(f.Items)
	f.UndoSeconds = int(s.undoWindow().Seconds())
	writeJSON(w, http.StatusOK, f.withLists())
}

func (s *Server) undoWindow() time.Duration {
	return cmp.Or(s.cfg.UndoWindow, defaultUndoWindow)
}

// localFeed is this server's part: the backend's items but those an action
// waits to take, and the failing setup checks.
func (s *Server) localFeed(ctx context.Context, fb FeedBackend) (Feed, error) {
	f, err := fb.Feed(ctx)
	if err != nil {
		return Feed{}, err //nolint:wrapcheck // the backend says what it was doing
	}
	pending := s.actions.pendingItems()
	f.Items = slices.DeleteFunc(f.Items, func(it FeedItem) bool { return pending[it.ID] })
	f.Items = append(f.Items, s.setupItems(ctx)...)
	return f.stamped(s.cfg.Server), nil
}

// withPeers joins every peer's part to f, read in parallel; one that does
// not answer is a connection item.
func (s *Server) withPeers(ctx context.Context, f Feed) Feed {
	if s.cfg.Peers == nil {
		return f
	}
	peers := s.cfg.Peers(ctx)
	parts := make([]Feed, len(peers))
	var wg sync.WaitGroup
	for i, p := range peers {
		wg.Go(func() { parts[i] = peerFeed(ctx, p) })
	}
	wg.Wait()
	for _, p := range parts {
		f.Items = append(f.Items, p.Items...)
		f.Merging = append(f.Merging, p.Merging...)
		f.Resolved = append(f.Resolved, p.Resolved...)
	}
	return f
}

func peerFeed(ctx context.Context, p FeedPeer) Feed {
	err := p.Err
	if err == nil {
		ctx, cancel := context.WithTimeout(ctx, peerTimeout)
		defer cancel()
		var f Feed
		if f, err = p.Client.Feed(ctx, true); err == nil {
			// The peer stamps its own name, which is how it is known here.
			return f.stamped(p.Name)
		}
	}
	return Feed{Items: []FeedItem{{
		ID: FeedConnection + ":" + p.Name, Server: p.Name, Kind: FeedConnection,
		Title:   fmt.Sprintf("Server %s does not answer", p.Name),
		Why:     "its items cannot be read until it answers; afm asks it again on every read",
		Details: fmt.Sprintf("%v\nStart it with afm start %s, or check its token file.", err, p.Name),
	}}}
}

// peer is the named peer, or an error saying there is none.
func (s *Server) peer(ctx context.Context, name string) (FeedPeer, error) {
	if s.cfg.Peers != nil {
		for _, p := range s.cfg.Peers(ctx) {
			if p.Name == name {
				return p, nil
			}
		}
	}
	return FeedPeer{}, fmt.Errorf("no other server is named %q: %w", name, ErrNotFound)
}

// remote reports whether a request naming server is for another server.
func (s *Server) remote(server string) bool {
	return server != "" && server != s.cfg.Server
}

func (s *Server) feedAct(w http.ResponseWriter, r *http.Request) {
	var req FeedActRequest
	if !decode(w, r, &req) {
		return
	}
	req.By = who(r, req.By)
	if s.remote(req.Server) {
		s.forward(w, r, req.Server, func(ctx context.Context, c *Client) (FeedAction, error) {
			fwd := req
			fwd.Server = ""
			return c.FeedAct(ctx, fwd)
		})
		return
	}
	fb, err := s.feedBackend()
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	it, opt, err := s.actionable(r.Context(), fb, req)
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	a, err := s.actions.take(r.Context(), fb, it, opt, req, s.undoWindow())
	a.Server = s.cfg.Server
	s.answer(w, a, err)
}

// actionable finds the request's item in this server's feed now, and the
// option, checking the text against what the option takes.
func (s *Server) actionable(ctx context.Context, fb FeedBackend, req FeedActRequest) (FeedItem, FeedOption, error) {
	f, err := s.localFeed(ctx, fb)
	if err != nil {
		return FeedItem{}, FeedOption{}, err
	}
	i := slices.IndexFunc(f.Items, func(it FeedItem) bool { return it.ID == req.Item })
	if i < 0 {
		return FeedItem{}, FeedOption{}, fmt.Errorf("item %q is not in the feed now: %w", req.Item, ErrNotFound)
	}
	it := f.Items[i]
	j := slices.IndexFunc(it.Options, func(o FeedOption) bool { return o.ID == req.Option })
	if j < 0 {
		return FeedItem{}, FeedOption{}, fmt.Errorf("item %q has no option %q: %w", req.Item, req.Option, ErrInvalid)
	}
	opt := it.Options[j]
	text := strings.TrimSpace(req.Text)
	switch {
	case opt.Text == TextRequired && text == "":
		return FeedItem{}, FeedOption{}, fmt.Errorf("option %q needs a typed answer: %w", opt.ID, ErrInvalid)
	case opt.Text == TextNone && text != "":
		return FeedItem{}, FeedOption{}, fmt.Errorf("option %q takes no typed answer: %w", opt.ID, ErrInvalid)
	}
	return it, opt, nil
}

func (s *Server) feedUndo(w http.ResponseWriter, r *http.Request) {
	var req FeedUndoRequest
	if !decode(w, r, &req) {
		return
	}
	if s.remote(req.Server) {
		s.forward(w, r, req.Server, func(ctx context.Context, c *Client) (FeedAction, error) {
			return c.FeedUndo(ctx, "", req.Action)
		})
		return
	}
	a, err := s.actions.undo(req.Action)
	a.Server = s.cfg.Server
	s.answer(w, a, err)
}

// forward makes call on the named peer and answers what it answered; a
// peer that does not answer is a 502.
func (s *Server) forward(w http.ResponseWriter, r *http.Request, name string, call func(context.Context, *Client) (FeedAction, error)) {
	p, err := s.peer(r.Context(), name)
	if err != nil {
		s.answer(w, nil, err)
		return
	}
	if p.Err == nil {
		var a FeedAction
		if a, err = call(r.Context(), p.Client); err == nil {
			a.Server = name
			writeJSON(w, http.StatusOK, a)
			return
		}
		var se *statusError
		if errors.As(err, &se) || errors.Is(err, ErrInvalid) {
			// The peer answered: its refusal is the answer.
			s.answer(w, nil, err)
			return
		}
	}
	writeJSON(w, http.StatusBadGateway, errorResponse{Error: fmt.Sprintf("server %s does not answer: %v", name, cmp.Or(p.Err, err))})
}

// feedActions are the actions taken through the feed, each pending until
// its undo window ends, by id. Only pending ones matter once taken; the
// rest are kept for undo to refuse with a reason.
type feedActions struct {
	mu   sync.Mutex
	next int
	byID map[string]*feedAction
}

type feedAction struct {
	FeedAction
	timer *time.Timer
}

// pendingItems are the items an action waits to take.
func (a *feedActions) pendingItems() map[string]bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[string]bool{}
	for _, x := range a.byID {
		if x.State == ActionPending {
			out[x.Item] = true
		}
	}
	return out
}

// take takes opt on it now, or, when opt can be undone, once window ends.
func (a *feedActions) take(ctx context.Context, fb FeedBackend, it FeedItem, opt FeedOption, req FeedActRequest, window time.Duration) (FeedAction, error) {
	a.mu.Lock()
	if a.byID == nil {
		a.byID = map[string]*feedAction{}
	}
	a.next++
	x := &feedAction{FeedAction: FeedAction{ID: fmt.Sprintf("a%d", a.next), Item: it.ID, Option: opt.ID}}
	a.byID[x.ID] = x
	if !opt.Undo {
		a.mu.Unlock()
		return a.run(ctx, fb, x, it, req)
	}
	until := time.Now().Add(window)
	x.State, x.UndoUntil = ActionPending, &until
	// The request ends long before the window does; the action is the
	// server's from here.
	later := context.WithoutCancel(ctx)
	x.timer = time.AfterFunc(window, func() { _, _ = a.run(later, fb, x, it, req) })
	out := x.FeedAction
	a.mu.Unlock()
	return out, nil
}

// run takes x's option unless it was undone first, and records how it went.
func (a *feedActions) run(ctx context.Context, fb FeedBackend, x *feedAction, it FeedItem, req FeedActRequest) (FeedAction, error) {
	a.mu.Lock()
	if x.State == ActionUndone {
		a.mu.Unlock()
		return x.FeedAction, nil
	}
	x.State = "taking"
	a.mu.Unlock()
	result, err := fb.TakeFeedOption(ctx, it, req.Option, strings.TrimSpace(req.Text), req.By)
	a.mu.Lock()
	defer a.mu.Unlock()
	x.State, x.Result, x.UndoUntil = ActionDone, result, nil
	if err != nil {
		x.State, x.Result = ActionFailed, err.Error()
	}
	return x.FeedAction, err //nolint:wrapcheck // the action's own error, as its own call answers it
}

// undo stops a pending action before it is taken.
func (a *feedActions) undo(id string) (FeedAction, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	x, ok := a.byID[id]
	if !ok {
		return FeedAction{}, fmt.Errorf("no action %q: %w", id, ErrNotFound)
	}
	if x.State != ActionPending || x.timer == nil || !x.timer.Stop() {
		return x.FeedAction, fmt.Errorf("action %s can no longer be undone: it is %s: %w", id, cmp.Or(x.State, "taken"), ErrConflict)
	}
	x.State, x.UndoUntil = ActionUndone, nil
	return x.FeedAction, nil
}

// Feed is the operator feed: this server's part alone when local.
func (c *Client) Feed(ctx context.Context, local bool) (Feed, error) {
	var q url.Values
	if local {
		q = url.Values{"local": {"1"}}
	}
	var f Feed
	return f, c.do(ctx, http.MethodGet, "/feed", q, nil, &f)
}

// FeedAct takes an option on a feed item.
func (c *Client) FeedAct(ctx context.Context, req FeedActRequest) (FeedAction, error) {
	var a FeedAction
	return a, c.do(ctx, http.MethodPost, "/feed/act", nil, req, &a)
}

// FeedUndo undoes a pending action on server ("" the one called).
func (c *Client) FeedUndo(ctx context.Context, server, action string) (FeedAction, error) {
	var a FeedAction
	return a, c.do(ctx, http.MethodPost, "/feed/undo", nil, FeedUndoRequest{Server: server, Action: action}, &a)
}
