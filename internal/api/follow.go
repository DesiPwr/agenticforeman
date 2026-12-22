package api

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/intake"
)

// FollowRequest is a requirements document to follow in a git repository.
// Path is the file in a working copy on the server's machine, absolute;
// Repo the target repo review reads, as `afm intake draft --repo` takes
// it. Name is the document's name in clause ids, from the file name when
// empty.
type FollowRequest struct {
	Path string `json:"path"`
	Epic string `json:"epic"`
	Repo string `json:"repo"`
	Name string `json:"name,omitempty"`
	By   string `json:"by,omitempty"`
	// Existing takes the first version in as the baseline the epic's
	// existing tickets were written from: no review, no drafting.
	Existing bool `json:"existing,omitempty"`
}

// Followed is a document afm follows. Latest is the version of it taken in
// last, in intake LatestIntake; empty before any. ReadAt is when its
// repository was last read, CheckedAt when that was last tried, and Error
// why the last try failed. Unversioned is set when its text changed but
// its version line did not: it names the version it still states, and
// that text is not taken in.
type Followed struct {
	ID           int64      `json:"id"`
	Path         string     `json:"path"`
	Name         string     `json:"name"`
	Epic         string     `json:"epic"`
	Repo         string     `json:"repo"`
	By           string     `json:"by"`
	Created      time.Time  `json:"created"`
	Latest       string     `json:"latest,omitempty"`
	LatestIntake int64      `json:"latest_intake,omitempty"`
	ReadAt       *time.Time `json:"read_at,omitempty"`
	CheckedAt    *time.Time `json:"checked_at,omitempty"`
	Error        string     `json:"error,omitempty"`
	Unversioned  string     `json:"unversioned,omitempty"`
}

// VersionNews is what a new version of a followed document brought, as an
// inbox item carries it: its clauses changed, added and removed against
// From (all its clauses are Added when it was the first taken in), the
// delta's proposals still waiting for a person, review's questions still
// open, and where its review stands (reviewing, failed, or empty once done).
// Report is what afm recommends for each changed clause.
type VersionNews struct {
	Doc       string `json:"doc"`
	Version   string `json:"version"`
	From      string `json:"from,omitempty"`
	Changed   int    `json:"changed"`
	Added     int    `json:"added"`
	Removed   int    `json:"removed"`
	Edits     int    `json:"edits"`
	Tickets   int    `json:"tickets"`
	Questions int    `json:"questions"`
	Stage     string `json:"stage,omitempty"`

	Report []ClauseReport `json:"report,omitempty"`
}

// InboxDocument is the inbox kind of a followed document's news: a new
// version taken in, or text changed without a new version.
const InboxDocument = "document"

// InboxGitHubLimit is the inbox kind of the notice that GitHub's API
// allowance is low; its Text says when it resets.
const InboxGitHubLimit = "github_limit"

func (s *Server) followDoc(w http.ResponseWriter, r *http.Request) {
	var o FollowRequest
	if !decode(w, r, &o) {
		return
	}
	if err := checkFollow(o); err != nil {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: err.Error()})
		return
	}
	o.By = who(r, o.By)
	f, err := s.b.Follow(r.Context(), o)
	s.answer(w, f, err)
}

func checkFollow(o FollowRequest) error {
	switch {
	case strings.TrimSpace(o.Path) == "":
		return fmt.Errorf("following needs the document's path")
	case !filepath.IsAbs(o.Path):
		return fmt.Errorf("the document's path %q must be absolute: the server reads it", o.Path)
	case strings.TrimSpace(o.Epic) == "":
		return fmt.Errorf("following needs the epic the document is for")
	case strings.TrimSpace(o.Repo) == "":
		return fmt.Errorf("following needs the repo review reads")
	case o.Name != "":
		return intake.CheckName(o.Name) //nolint:wrapcheck // it says what is wrong
	}
	return nil
}

func (s *Server) following(w http.ResponseWriter, r *http.Request) {
	fs, err := s.b.Following(r.Context())
	s.answer(w, fs, err)
}

// Follow starts following a document, reads it once, and returns it as
// that read left it.
func (c *Client) Follow(ctx context.Context, o FollowRequest) (Followed, error) {
	var f Followed
	return f, c.do(ctx, http.MethodPost, "/intake/follow", nil, o, &f)
}

// Following lists the documents afm follows.
func (c *Client) Following(ctx context.Context) ([]Followed, error) {
	var fs []Followed
	return fs, c.do(ctx, http.MethodGet, "/intake/following", nil, nil, &fs)
}
