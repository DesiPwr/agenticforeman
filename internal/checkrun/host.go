package checkrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkproc"
	"github.com/DesiPwr/agenticforeman/internal/safeenv"
)

const outputTail = 8 << 10

// runHost runs command in dir as the review gate runs a check: with sh,
// env added, no afm keys, in its own process group so whatever it started
// is stopped when it ends, recorded with rec while it runs. What it prints
// also goes to w as it comes. It returns the end of the output and whether
// the check passed. The gate's own runner cannot be used here: the review
// package imports the hub, which imports this one.
func runHost(ctx context.Context, dir string, env []string, command string, limit time.Duration, w io.Writer, rec *checkproc.Recorder) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	//nolint:gosec // G204: the repo's own configured check command.
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = dir
	cmd.Env = safeenv.Without(append(os.Environ(), env...))
	var buf bytes.Buffer
	out := io.MultiWriter(&lockedWriter{w: &buf}, w)
	cmd.Stdout, cmd.Stderr = out, out
	err := checkproc.Run(ctx, cmd, rec)
	text := tail(buf.String())
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return tail(fmt.Sprintf("timed out after %v\n%s", limit, text)), false
	}
	if err != nil && text == "" {
		text = err.Error()
	}
	return text, err == nil
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p) //nolint:wrapcheck // a buffer's write
}

func tail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > outputTail {
		s = "...\n" + s[len(s)-outputTail:]
	}
	return s
}

// streamer records what a running check prints as output events, at most
// once per flush interval, so the ticket page follows a long check.
type streamer struct {
	r    *Runner
	ctx  context.Context //nolint:containedctx // lives only as long as one check
	key  string
	id   int64
	name string

	mu   sync.Mutex
	buf  bytes.Buffer
	done chan struct{}
	wg   sync.WaitGroup
}

func (r *Runner) streamer(ctx context.Context, key string, id int64, name string) *streamer {
	s := &streamer{r: r, ctx: ctx, key: key, id: id, name: name, done: make(chan struct{})}
	s.wg.Go(s.loop)
	return s
}

func (s *streamer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p) //nolint:wrapcheck // a buffer's write
}

func (s *streamer) loop() {
	t := time.NewTicker(s.r.cfg.Flush)
	defer t.Stop()
	for {
		select {
		case <-s.done:
			s.flush()
			return
		case <-t.C:
			s.flush()
		}
	}
}

// flush records what was printed since the last flush, if anything.
func (s *streamer) flush() {
	s.mu.Lock()
	text := s.buf.String()
	s.buf.Reset()
	s.mu.Unlock()
	if strings.TrimSpace(text) == "" {
		return
	}
	s.r.record(s.ctx, s.key, EventOutput, Output{Request: s.id, Name: s.name, Output: tail(text)})
}

// stop records the last of the output and ends the loop.
func (s *streamer) stop() {
	close(s.done)
	s.wg.Wait()
}
