package worker

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// defaultQueuePoll is how often a waiting check asks the conductor again.
const defaultQueuePoll = 5 * time.Second

// conductorQueue has a leased ticket's in-stack checks wait in the
// conductor's check queue: a worker never decides on its own
// when one starts. It asks under one ID until the queue admits the check,
// and tells the conductor what the check used when it ends.
type conductorQueue struct {
	c     *Client
	lease string
	repo  string
	every time.Duration // zero is defaultQueuePoll
}

// ConductorQueue has checks run here under lease, in a ticket of repo,
// wait in the conductor's check queue: the agents' hub on a worker runs
// stack_test through it.
func ConductorQueue(c *Client, lease, repo string) sandbox.Admitter {
	return conductorQueue{c: c, lease: lease, repo: repo}
}

func (q conductorQueue) AdmitCheck(ctx context.Context, _, name string) (func(context.Context, sandbox.CheckRun), error) {
	ask := &workerproto.CheckAdmit{Machine: q.c.Machine(), Lease: q.lease, ID: rand.Text(), Repo: q.repo, Check: name}
	for {
		ans, err := q.c.AdmitCheck(ctx, ask)
		if err != nil {
			return nil, err
		}
		if ans.Admitted {
			break
		}
		t := time.NewTimer(cmp.Or(q.every, defaultQueuePoll))
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, fmt.Errorf("wait for room to run %s: %w", name, ctx.Err())
		case <-t.C:
		}
	}
	return func(ctx context.Context, rc sandbox.CheckRun) {
		done := &workerproto.CheckDone{Machine: ask.Machine, Lease: q.lease, ID: ask.ID, Cores: rc.Cores, CoresPeak: rc.CoresPeak,
			MemoryPeak: rc.MemoryPeak}
		// The room is freed whatever became of the build.
		_ = q.c.CheckDone(context.WithoutCancel(ctx), done)
	}, nil
}

// AdmitCheck asks the conductor's check queue whether the check may start.
func (c *Client) AdmitCheck(ctx context.Context, a *workerproto.CheckAdmit) (*workerproto.CheckAdmitAnswer, error) {
	_, out, err := c.post(ctx, c.path("checks", "admit"), a)
	if err != nil {
		return nil, err
	}
	m, err := workerproto.Decode(bytes.TrimSpace(out))
	if err != nil {
		return nil, fmt.Errorf("read the check queue's answer: %w", err)
	}
	ans, ok := m.(*workerproto.CheckAdmitAnswer)
	if !ok {
		return nil, fmt.Errorf("the conductor answered a check's ask with a %s", m.Kind())
	}
	return ans, nil
}

// CheckDone tells the conductor's check queue an admitted check ended.
func (c *Client) CheckDone(ctx context.Context, d *workerproto.CheckDone) error {
	_, _, err := c.post(ctx, c.path("checks", "done"), d)
	return err
}
