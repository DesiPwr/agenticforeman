package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// TryOptions is a stack try: bring up a repo's ticket stack on a throwaway
// worktree of its base, run its setup and checks, and tear it all down.
// ProjectName takes a kept project's options; Options gives them, or
// overrides the project's repo, base and stack. Recipe names the pack's
// recipe; empty takes the one for the GitHub repo, if any. Keep leaves the
// stack up for a person.
type TryOptions struct {
	ProjectName string     `json:"project,omitempty"`
	Recipe      string     `json:"recipe,omitempty"`
	Keep        bool       `json:"keep,omitempty"`
	Options     RunOptions `json:"options"`
}

// How a step of a try went.
const (
	StepRunning     = "running"
	StepPassed      = "passed"
	StepFailed      = "failed"
	StepInterrupted = "interrupted"
)

// TryStep is one step of a try as it starts and as it ends. A failed step
// carries the end of its output; the one that failed the try also the
// service logs that matter.
type TryStep struct {
	Name   string        `json:"name"`
	Status string        `json:"status"`
	Took   time.Duration `json:"took,omitempty"`
	Output string        `json:"output,omitempty"`
	Logs   string        `json:"logs,omitempty"`
}

// TryResult is how a try went: every step, the step that failed it, the
// stack's peak memory in bytes, and with Keep how to reach and remove what
// was left.
type TryResult struct {
	Passed      bool      `json:"passed"`
	Interrupted bool      `json:"interrupted,omitempty"`
	Dir         string    `json:"dir"`
	Branch      string    `json:"branch"`
	Project     string    `json:"project,omitempty"`
	Recipe      string    `json:"recipe,omitempty"` // the pack recipe the stack came from, if any
	Steps       []TryStep `json:"steps"`
	Failed      *TryStep  `json:"failed,omitempty"`
	PeakMemory  int64     `json:"peak_memory,omitempty"`
	// Warnings say what a try that passed may still meet in a run, such as
	// a stack that needs more than Docker's whole memory.
	Warnings []string   `json:"warnings,omitempty"`
	Kept     *KeptStack `json:"kept,omitempty"`
}

// KeptStack is how a person reaches a kept try and removes it after.
type KeptStack struct {
	Reach  []string `json:"reach"`
	Remove []string `json:"remove"`
}

// TryEvent is one event of a try's stream: "step" carries a step, "done"
// the result, or the error that ended the try.
type TryEvent struct {
	Step   *TryStep   `json:"step,omitempty"`
	Result *TryResult `json:"result,omitempty"`
	Error  string     `json:"error,omitempty"`
}

// Kinds of a try's events.
const (
	tryStep = "step"
	tryDone = "done"
)

// tryStack runs a try for as long as the caller stays: its progress goes
// out as server-sent events, and a caller that hangs up ends the try,
// which then tears its stack down. A try refused before its first step
// answers with an error status, as any call does.
func (s *Server) tryStack(w http.ResponseWriter, r *http.Request) {
	var o TryOptions
	if !decode(w, r, &o) {
		return
	}
	if o.ProjectName == "" && strings.TrimSpace(o.Options.Repo) == "" {
		writeJSON(w, http.StatusBadRequest, errorResponse{Error: "a try needs a project or a repo"})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "streaming is not supported"})
		return
	}
	ts := &tryStream{w: w, flusher: flusher}
	stop := ts.keepAlive(s.cfg.KeepAlive)
	res, err := s.b.TryStack(r.Context(), o, func(st TryStep) { ts.send(tryStep, TryEvent{Step: &st}) })
	stop()
	if err != nil && !ts.started() {
		s.answer(w, nil, err)
		return
	}
	ev := TryEvent{Result: &res}
	if err != nil {
		ev = TryEvent{Error: err.Error()}
	}
	ts.send(tryDone, ev)
}

// tryStream writes a try's events. The status goes out with the first.
type tryStream struct {
	mu      sync.Mutex
	w       http.ResponseWriter
	flusher http.Flusher
	open    bool
}

func (t *tryStream) started() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.open
}

func (t *tryStream) begin() {
	if t.open {
		return
	}
	t.w.Header().Set("Content-Type", "text/event-stream")
	t.w.Header().Set("Cache-Control", "no-cache")
	t.w.WriteHeader(http.StatusOK)
	t.open = true
}

// send writes one event. A caller gone is not an error here: the try's
// context ends with it.
func (t *tryStream) send(kind string, ev TryEvent) {
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.begin()
	_, _ = fmt.Fprintf(t.w, "event: %s\ndata: %s\n\n", kind, b)
	t.flusher.Flush()
}

// keepAlive writes a comment line every so often once the stream is open,
// as a stack can take minutes to come up; stop ends it.
func (t *tryStream) keepAlive(every time.Duration) func() {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				t.mu.Lock()
				if t.open {
					_, _ = fmt.Fprint(t.w, ": keep-alive\n\n")
					t.flusher.Flush()
				}
				t.mu.Unlock()
			}
		}
	})
	return func() {
		close(done)
		wg.Wait()
	}
}

// TryStack runs a stack try on the server, calling fn with each step as it
// starts and ends, and returns its result. Cancelling ctx hangs up, which
// ends the try and has the server tear its stack down.
func (c *Client) TryStack(ctx context.Context, o TryOptions, fn func(TryStep)) (TryResult, error) {
	b, err := json.Marshal(o)
	if err != nil {
		return TryResult{}, fmt.Errorf("encode request: %w", err)
	}
	resp, err := c.send(ctx, http.MethodPost, "/stacks/try", nil, strings.NewReader(string(b)))
	if err != nil {
		return TryResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	res, err := readTry(resp.Body, fn)
	if ctx.Err() != nil {
		return res, fmt.Errorf("the try was interrupted: %w", ctx.Err())
	}
	return res, err
}

// readTry follows a try's stream to its done event.
func readTry(r io.Reader, fn func(TryStep)) (TryResult, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var ev TryEvent
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			return TryResult{}, fmt.Errorf("read try event: %w", err)
		}
		switch {
		case ev.Step != nil:
			fn(*ev.Step)
		case ev.Error != "":
			return TryResult{}, errors.New(ev.Error)
		case ev.Result != nil:
			return *ev.Result, nil
		}
	}
	if err := sc.Err(); err != nil {
		return TryResult{}, fmt.Errorf("read the try: %w", err)
	}
	return TryResult{}, errors.New("the server ended the try before it finished")
}
