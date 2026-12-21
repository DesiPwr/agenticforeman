package claudecli

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/hub"
)

// checkTools are the hub tools that wait on a check afm runs. A turn's time
// cap stops while it waits on one, since the wait is the check's time, held
// to the check's own timeout, not the agent's.
var checkTools = map[string]bool{hub.ToolPrefix + "run_check": true, hub.ToolPrefix + "stack_test": true}

// checkWait is one call to a check tool: what it ran, when it began, and
// how long it took, zero while it goes on.
type checkWait struct {
	what  string
	began time.Time
	took  time.Duration
	done  bool
}

// turnClock is a turn's time cap, counting only the time the agent is not
// waiting on a check. expire is called once, when the counted time reaches
// the cap.
type turnClock struct {
	limit  time.Duration
	expire func()
	now    func() time.Time

	mu      sync.Mutex
	used    time.Duration // counted before the current stretch
	since   time.Time     // start of the current counted stretch; zero while paused
	timer   *time.Timer
	waits   []*checkWait
	pending map[string]*checkWait // by tool call id
}

// startClock starts counting limit, calling expire when it runs out.
func startClock(limit time.Duration, expire func()) *turnClock {
	c := &turnClock{limit: limit, expire: expire, now: time.Now, pending: map[string]*checkWait{}}
	c.since = c.now()
	c.timer = time.AfterFunc(limit, expire)
	return c
}

// stop ends the clock, so expire is not called after the turn.
func (c *turnClock) stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.timer.Stop()
}

// toolStarted pauses the clock when a check tool is called, for as long as
// any check call is pending.
func (c *turnClock) toolStarted(id, name string, input json.RawMessage) {
	if !checkTools[name] || id == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.pending[id]; ok {
		return
	}
	now := c.now()
	if len(c.pending) == 0 && c.timer.Stop() {
		c.used += now.Sub(c.since)
		c.since = time.Time{}
	}
	w := &checkWait{what: checkName(name, input), began: now}
	c.pending[id] = w
	c.waits = append(c.waits, w)
}

// toolEnded counts time again once the last pending check call returns.
func (c *turnClock) toolEnded(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	w, ok := c.pending[id]
	if !ok {
		return
	}
	now := c.now()
	w.took, w.done = now.Sub(w.began), true
	delete(c.pending, id)
	if len(c.pending) > 0 || !c.since.IsZero() {
		return
	}
	c.since = now
	c.timer = time.AfterFunc(max(c.limit-c.used, 0), c.expire)
}

// killed says what the turn did with its time when its cap ran out: the
// cap, and each check it waited on, which the cap did not count, with how
// long each ran and whether it was still running.
func (c *turnClock) killed() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	msg := fmt.Sprintf("agent killed after %v", c.limit)
	if len(c.waits) == 0 {
		return msg
	}
	now := c.now()
	parts := make([]string, len(c.waits))
	for i, w := range c.waits {
		if w.done {
			parts[i] = fmt.Sprintf("%s for %v", w.what, w.took.Round(time.Millisecond))
		} else {
			parts[i] = fmt.Sprintf("%s for %v, still running", w.what, now.Sub(w.began).Round(time.Millisecond))
		}
	}
	return fmt.Sprintf("%s of its own work, not counting its waits on checks: %s", msg, strings.Join(parts, "; "))
}

// checkName is a check call as a person reads it, such as "run_check make
// test" or "stack_test test TestX".
func checkName(tool string, input json.RawMessage) string {
	var a struct {
		Check   string `json:"check"`
		Test    string `json:"test"`
		Package string `json:"package"`
	}
	_ = json.Unmarshal(input, &a)
	name := strings.TrimPrefix(tool, hub.ToolPrefix)
	switch {
	case a.Check != "":
		return name + " " + a.Check
	case a.Test != "":
		return fmt.Sprintf("%s test %s in %s", name, a.Test, a.Package)
	}
	return name
}
