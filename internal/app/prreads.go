package app

import (
	"context"
	"fmt"
	"sync"
	"time"
)

const (
	// prReadWait is how long a page waits for afm's read of the pull
	// requests it shows before answering from what afm last recorded, so
	// the inbox and the epic page answer within a second however slow
	// GitHub is.
	prReadWait = 500 * time.Millisecond
	// prReadTimeout bounds one pull request's read, so a GitHub that never
	// answers does not hold the next read back for ever.
	prReadTimeout = time.Minute
)

// prReads are the server's reads of open pull requests from GitHub, each
// recording what its pull request waits on (reviewWait). They run apart
// from the page that starts them, one per pull request at a time, and stop
// when the server closes.
type prReads struct {
	// wait is how long a page waits: prReadWait, but a test sets its own
	// so a loaded machine never decides what it sees.
	wait time.Duration

	mu      sync.Mutex
	reading map[string]chan struct{} // by run/ticket, closed when read
	failed  map[string]string        // by run/ticket, why its last read failed

	wg   sync.WaitGroup
	stop chan struct{}
	once sync.Once
}

func newPRReads() *prReads {
	return &prReads{wait: prReadWait, reading: map[string]chan struct{}{}, failed: map[string]string{}, stop: make(chan struct{})}
}

func readKey(o openPR) string { return fmt.Sprintf("%d/%s", o.run.ID, o.ticket.Key) }

// close stops the reads under way and waits for them to end.
func (r *prReads) close() {
	r.once.Do(func() { close(r.stop) })
	r.wg.Wait()
}

// failure is why o's last read failed, "" when it did not.
func (r *prReads) failure(o openPR) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failed[readKey(o)]
}

// readPRs reads open's pull requests from GitHub in the background, one
// not already being read starting a read, and waits for them until the
// wait is over or ctx ends. What each read recorded is in the store; the
// caller answers from there either way.
func (b *backend) readPRs(ctx context.Context, open []openPR) {
	r := b.prReads
	var waits []chan struct{}
	r.mu.Lock()
	for _, o := range open {
		k := readKey(o)
		done, ok := r.reading[k]
		if !ok {
			done = make(chan struct{})
			r.reading[k] = done
			r.wg.Add(1)
			// The read outlives the page that starts it.
			go b.readPR(context.WithoutCancel(ctx), o, done)
		}
		waits = append(waits, done)
	}
	r.mu.Unlock()
	if len(waits) == 0 {
		return
	}
	timer := time.NewTimer(r.wait)
	defer timer.Stop()
	for _, done := range waits {
		select {
		case <-done:
		case <-timer.C:
			return
		case <-ctx.Done():
			return
		}
	}
}

// readPR reads one pull request and records what it waits on, keeping why
// a read failed so the page can say so. Closing the server stops it.
func (b *backend) readPR(ctx context.Context, o openPR, done chan struct{}) {
	r := b.prReads
	defer r.wg.Done()
	ctx, cancel := context.WithTimeout(ctx, prReadTimeout)
	defer cancel()
	go func() {
		select {
		case <-r.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	_, _, err := b.reviewWait(ctx, o)
	r.mu.Lock()
	defer r.mu.Unlock()
	k := readKey(o)
	if err != nil {
		r.failed[k] = err.Error()
	} else {
		delete(r.failed, k)
	}
	delete(r.reading, k)
	close(done)
}
