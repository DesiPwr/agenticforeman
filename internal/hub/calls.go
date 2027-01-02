package hub

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

// methodCancelled is the notification that a client stopped waiting for a
// request, as Claude Code sends when a tool call passes its time limit.
const methodCancelled = "notifications/cancelled"

// eachLine calls answer for each line of r in turn, until r ends, answer
// fails or ctx is done. It reads on while an answer is made, so a client that
// stops waiting for a request ends that request's context at once. Left
// running, a call nobody waits for held up every later one, and a repeat of a
// long check was read only when the check had ended, too late to wait on it,
// so the check ran again.
func eachLine(ctx context.Context, r io.Reader, answer func(ctx context.Context, line []byte) error) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	q := &callQueue{ready: make(chan struct{}, 1)}
	go q.read(r)
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("hub: %w", err)
		}
		c, ended, err := q.next(ctx)
		if ended {
			return err
		}
		if c == nil {
			select {
			case <-ctx.Done():
			case <-q.ready:
			}
			continue
		}
		if c.ctx.Err() == nil {
			err = answer(c.ctx, c.line)
		}
		q.done(c)
		if err != nil {
			return err
		}
	}
}

// readCall is one line read, its context ended when the client cancels it.
type readCall struct {
	id     string
	line   []byte
	ctx    context.Context //nolint:containedctx // one call's own, for its cancel
	cancel context.CancelFunc
	gone   bool
}

// callQueue is the lines read and not yet answered, in order.
type callQueue struct {
	ready chan struct{}

	mu      sync.Mutex
	waiting []*readCall
	current *readCall
	ended   bool
	err     error
}

// read takes each line of r as it comes, a cancellation at once.
func (q *callQueue) read(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), maxLine)
	for sc.Scan() {
		if len(sc.Bytes()) > 0 {
			q.take(bytes.Clone(sc.Bytes()))
		}
	}
	q.mu.Lock()
	q.ended = true
	if err := sc.Err(); err != nil {
		q.err = fmt.Errorf("hub: read request: %w", err)
	}
	q.mu.Unlock()
	q.wake()
}

func (q *callQueue) take(line []byte) {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			RequestID json.RawMessage `json:"requestId"`
		} `json:"params"`
	}
	// A line that does not parse is answered as any other, with an error.
	_ = json.Unmarshal(line, &m)
	q.mu.Lock()
	if m.Method == methodCancelled {
		q.cancelLocked(string(m.Params.RequestID))
		q.mu.Unlock()
		return
	}
	q.waiting = append(q.waiting, &readCall{id: string(m.ID), line: line})
	q.mu.Unlock()
	q.wake()
}

// cancelLocked ends request id's call, being answered or still waiting.
func (q *callQueue) cancelLocked(id string) {
	if id == "" {
		return
	}
	if q.current != nil && q.current.id == id {
		q.current.cancel()
	}
	for _, c := range q.waiting {
		if c.id == id {
			c.gone = true
		}
	}
}

// next is the next call to answer, nil when none waits, or true when no more
// will come, with why reading stopped.
func (q *callQueue) next(ctx context.Context) (*readCall, bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.waiting) == 0 {
		return nil, q.ended, q.err
	}
	c := q.waiting[0]
	q.waiting = q.waiting[1:]
	c.ctx, c.cancel = context.WithCancel(ctx)
	if c.gone {
		c.cancel()
	}
	q.current = c
	return c, false, nil
}

func (q *callQueue) done(c *readCall) {
	q.mu.Lock()
	q.current = nil
	q.mu.Unlock()
	c.cancel()
}

func (q *callQueue) wake() {
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

// cancelled reports whether ctx is done, as a call's is once the client
// stopped waiting for it.
func cancelled(ctx context.Context) bool { return ctx.Err() != nil }
