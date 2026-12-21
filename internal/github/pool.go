package github

import (
	"sync"
)

// Pool hands out one Client per repository, all counting into one Meter.
// A server keeps one, so its scheduler, inbox, pull request waits, merge
// checks and base checks share each repository's cache: a response one of
// them read is not read again by another moments later.
type Pool struct {
	cfg   Config
	meter *Meter

	mu      sync.Mutex
	clients map[string]*Client
}

// NewPool returns a pool whose clients take cfg's settings, each with its
// own repository. cfg.Meter, when nil, is a new meter on cfg.Now.
func NewPool(cfg Config) *Pool {
	if cfg.Meter == nil {
		cfg.Meter = NewMeter(cfg.Now, nil)
	}
	return &Pool{cfg: cfg, meter: cfg.Meter, clients: map[string]*Client{}}
}

// Client is the pool's client for repo, made the first time it is asked for.
func (p *Pool) Client(repo string) (*Client, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c, ok := p.clients[repo]; ok {
		return c, nil
	}
	cfg := p.cfg
	cfg.Repo = repo
	c, err := New(cfg)
	if err != nil {
		return nil, err
	}
	p.clients[repo] = c
	return c, nil
}

// Meter counts the calls of every client in the pool.
func (p *Pool) Meter() *Meter { return p.meter }
