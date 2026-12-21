package api

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// What a needs-me item asks of a person.
const (
	NeedQuestion = "question" // a question to answer
	NeedApprove  = "approve"  // drafts or changes to approve
	NeedPlan     = "plan"     // a run's plan to approve
	NeedMerge    = "merge"    // a pull request ready to merge
	NeedReview   = "review"   // a pull request blocked on review
	NeedHeld     = "held"     // a ticket afm holds, with why
	NeedQA       = "qa"       // a ticket QA sent back, not rebuilt yet
)

// NeedItem is one thing an epic waits on a person for. Count is how many
// it stands for: one, but the drafts and changes to approve are one item,
// since Approve all decides them together. Run, Ticket, Decision and PR
// say where its page is; zero when it has none.
type NeedItem struct {
	Kind     string `json:"kind"`
	Text     string `json:"text"`
	Count    int    `json:"count"`
	Run      int64  `json:"run,omitempty"`
	Ticket   string `json:"ticket,omitempty"`
	Decision int64  `json:"decision,omitempty"`
	PR       int    `json:"pr,omitempty"`
	URL      string `json:"url,omitempty"`
	// Since is when a pull request began waiting on a person, and Asked
	// whom afm asked to review it.
	Since *time.Time `json:"since,omitempty"`
	Asked []string   `json:"asked,omitempty"`
}

// NeedsMe is what an epic waits on a person for: Count things in Items,
// in the order Kind lists them above. Problem says what could not be read,
// such as GitHub for the pull requests ready to merge. Approvals are its
// pull requests waiting only on a person's approval, in merge-line order,
// which the epic page leads with; each is also one of Items.
type NeedsMe struct {
	Count     int            `json:"count"`
	Items     []NeedItem     `json:"items"`
	Problem   string         `json:"problem,omitempty"`
	Approvals []ApprovalWait `json:"approvals,omitempty"`
}

// ApprovalWait is a pull request waiting only on a person's approval on
// GitHub, and Unblocks how many of its run's unfinished tickets wait for
// it, directly or through others.
type ApprovalWait struct {
	Run      int64      `json:"run"`
	Ticket   string     `json:"ticket"`
	PR       int        `json:"pr"`
	URL      string     `json:"url"`
	Title    string     `json:"title,omitempty"`
	Since    *time.Time `json:"since,omitempty"`
	Unblocks int        `json:"unblocks"`
}

// HomeEpic is one epic's card on Home. Followed says afm follows its PRD
// (intake by epic); an epic known only from its runs has no PRD badge.
// ActiveAt is its newest activity. Usage is the weekly plan usage its runs
// used so far, 0 to 1, summed over each run's first and last reading;
// UsageKnown is false while no run of it read one.
type HomeEpic struct {
	EpicRow
	Followed   bool       `json:"followed"`
	ReadAt     *time.Time `json:"read_at,omitempty"`
	StoppedAt  *time.Time `json:"stopped_at,omitempty"`
	StopReason string     `json:"stop_reason,omitempty"`
	ActiveAt   *time.Time `json:"active_at,omitempty"`
	Runs       []int64    `json:"runs"`
	NeedsMe    NeedsMe    `json:"needs_me"`
	Usage      float64    `json:"usage"`
	UsageKnown bool       `json:"usage_known"`
	// Outcome says what its runs did, counted from their tickets, such as
	// "4 of 4 merged" or "2 merged, 1 stopped", when no run of it is going.
	Outcome string `json:"outcome,omitempty"`
	// Activity is what afm does on it now and what comes next.
	Activity Activity `json:"activity"`
}

// HomeWeek is the plan's weekly usage now, as the server last read it.
// Reading is true while it has no current figure, and Failed says why the
// last read failed.
type HomeWeek struct {
	Weekly  float64    `json:"weekly"`
	At      *time.Time `json:"at,omitempty"`
	Reading bool       `json:"reading,omitempty"`
	Failed  string     `json:"failed,omitempty"`
}

// Home is the UI's first page: every epic the server knows, newest
// activity first, and the week's plan usage now. TrackerLimit, while the
// tracker is rate-limited, says until when ("Linear is rate-limited until
// 04:04"); afm waits it out and carries on, making no call but the retry.
//
// Unplaced are the tickets plans left in the tracker's ready state because
// no kept project holds the repo each needs.
type Home struct {
	Epics        []HomeEpic       `json:"epics"`
	Week         HomeWeek         `json:"week"`
	TrackerLimit string           `json:"tracker_limit,omitempty"`
	Unplaced     []UnplacedTicket `json:"unplaced"`
	// Pins are the tickets people pinned to a machine.
	Pins []PinnedTicket `json:"pins"`
}

// PinnedTicket is a ticket a person pinned to Machine, which builds every
// turn of it. Run is the newest run that has it, 0 for none yet; Waits is
// why it waits there now, such as for its machine to come online, empty
// when it does not wait.
type PinnedTicket struct {
	Ticket  string    `json:"ticket"`
	Machine string    `json:"machine"`
	By      string    `json:"by"`
	At      time.Time `json:"at"`
	Run     int64     `json:"run,omitempty"`
	Waits   string    `json:"waits,omitempty"`
}

// UnplacedTicket is a ticket a plan left out of every run because no kept
// project holds Repo, the repo it needs. It stays in the tracker's ready
// state, so a plan made once a project holds Repo picks it up. How says
// how to add that project.
type UnplacedTicket struct {
	Ticket string    `json:"ticket"`
	Repo   string    `json:"repo"`
	Epic   string    `json:"epic,omitempty"`
	How    string    `json:"how"`
	Since  time.Time `json:"since"`
}

// HomeBackend is a Backend that can lay out Home. It is apart from Backend
// so that a server without it still serves the rest.
type HomeBackend interface {
	Home(ctx context.Context) (Home, error)
	// HomePulse is a cheap fingerprint of what Home shows: it differs
	// whenever an epic's stage, runs, agents or tickets move.
	HomePulse(ctx context.Context) (string, error)
}

func (s *Server) homeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /home", s.home)
	mux.HandleFunc("GET /home/events", s.homeEvents)
}

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	hb, ok := s.b.(HomeBackend)
	if !ok {
		s.answer(w, nil, fmt.Errorf("this server has no home page: %w", ErrNotFound))
		return
	}
	h, err := hb.Home(r.Context())
	s.answer(w, h.withLists(), err)
}

// withLists is h with every list [] rather than nil.
func (h Home) withLists() Home {
	h.Epics = orEmpty(h.Epics)
	h.Unplaced = orEmpty(h.Unplaced)
	for i := range h.Epics {
		h.Epics[i].Runs = orEmpty(h.Epics[i].Runs)
		h.Epics[i].NeedsMe = h.Epics[i].NeedsMe.withLists()
		h.Epics[i].Activity = h.Epics[i].Activity.withLists()
	}
	return h
}

func (n NeedsMe) withLists() NeedsMe {
	n.Items = orEmpty(n.Items)
	return n
}

// Home is the UI's first page.
func (c *Client) Home(ctx context.Context) (Home, error) {
	var h Home
	return h, c.do(ctx, http.MethodGet, "/home", nil, nil, &h)
}
