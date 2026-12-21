package api

import (
	"context"
	"fmt"
	"net/http"
)

// SurfaceAccuracy is how well the plans of a repo predicted the surfaces
// its merged pull requests touched: Claims are the surfaces the
// merged tickets were planned to produce, Touched those their pull
// requests changed a file in, and Accuracy Touched over Claims, 0 with no
// claim. Records are each merge's, newest run first.
type SurfaceAccuracy struct {
	Repo     string          `json:"repo"`
	Claims   int             `json:"claims"`
	Touched  int             `json:"touched"`
	Accuracy float64         `json:"accuracy"`
	Records  []SurfaceRecord `json:"records"`
}

// SurfaceRecord is one merged ticket's claims against its pull request:
// the surfaces it was planned to produce, those it touched and those it
// did not, and the files it changed under no surface.
type SurfaceRecord struct {
	Run       int64    `json:"run"`
	Ticket    string   `json:"ticket"`
	PR        int      `json:"pr"`
	Claimed   []string `json:"claimed"`
	Touched   []string `json:"touched"`
	Untouched []string `json:"untouched"`
	Unmapped  []string `json:"unmapped"`
}

// SurfaceAccuracyReader is a Backend that keeps the surface record.
type SurfaceAccuracyReader interface {
	SurfaceAccuracy(ctx context.Context, repo string) (SurfaceAccuracy, error)
}

// SetupFixer is a Backend that lets the operator mark a setup stall fixed.
type SetupFixer interface {
	MarkSetupFixed(ctx context.Context, ref RunRef, key, by string) (ResumeResult, error)
}

// setupFixed answers POST /tickets/{key}/setup-fixed: the cause of the
// ticket's setup stall is fixed, so afm builds it again.
func (s *Server) setupFixed(w http.ResponseWriter, r *http.Request) {
	fx, ok := s.b.(SetupFixer)
	if !ok {
		s.answer(w, nil, fmt.Errorf("this server cannot mark setup stalls fixed: %w", ErrNotFound))
		return
	}
	withRun(w, r.URL.Query().Get("run"), func(run RunRef) {
		res, err := fx.MarkSetupFixed(r.Context(), run, r.PathValue("key"), who(r, r.URL.Query().Get("by")))
		s.answer(w, res, err)
	})
}

// surfaceAccuracy answers GET /repos/{owner}/{name}/surface-accuracy.
func (s *Server) surfaceAccuracy(w http.ResponseWriter, r *http.Request) {
	rd, ok := s.b.(SurfaceAccuracyReader)
	if !ok {
		s.answer(w, nil, fmt.Errorf("this server keeps no surface record: %w", ErrNotFound))
		return
	}
	got, err := rd.SurfaceAccuracy(r.Context(), r.PathValue("owner")+"/"+r.PathValue("name"))
	s.answer(w, got, err)
}
