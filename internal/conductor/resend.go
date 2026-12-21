package conductor

import "github.com/DesiPwr/agenticforeman/internal/workerproto"

// A worker's link sends a work request again when the answer was lost on
// the way, with the request's own id. The desk answers a repeat
// with the grant the first was given, while the worker has not started it,
// so a grant marked taken as the link dropped still reaches the worker.

// answer is a work request's id and the lease of the grant it was given.
type answer struct {
	request, lease string
}

// repeat is the answer to req from machine name when it repeats the
// machine's last request answered with a grant: that grant while its
// worker has not started it, nil once it has or the grant ended. false is
// a request not seen before.
func (d *Desk) repeat(name string, req *workerproto.WorkRequest) (*workerproto.WorkGrant, bool) {
	if req.Request == "" {
		return nil, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	a, ok := d.answered[name]
	if !ok || a.request != req.Request {
		return nil, false
	}
	tk := d.tasks[a.lease]
	if tk == nil || tk.takenAt.IsZero() || tk.started {
		return nil, true
	}
	g := tk.grant
	d.cfg.Log.Info("a work request sent again gets the grant it was given", "machine", name, "lease", a.lease, "ticket", g.Ticket.Key)
	return &g, true
}

// answeredWith notes that machine name's request was answered with lease's
// grant, so a repeat of it gets the same grant.
func (d *Desk) answeredWith(name, request, lease string) {
	if request == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.answered[name] = answer{request: request, lease: lease}
}

// forgetAnswer drops any answer naming lease; the caller holds the lock.
func (d *Desk) forgetAnswer(lease string) {
	for name, a := range d.answered {
		if a.lease == lease {
			delete(d.answered, name)
		}
	}
}
