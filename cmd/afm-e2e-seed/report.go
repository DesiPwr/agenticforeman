package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/app"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/workerjoin"
	"github.com/DesiPwr/agenticforeman/internal/workerproto"
)

// reportOptions are the e2e worker's reports: the approved
// machine they come from, the conductor they go to and its store, which
// holds the machine's key, a file of figures to set on each report, and
// how often.
type reportOptions struct {
	Machine   string
	Conductor string
	Store     string
	Figures   string
	Every     time.Duration
}

// reportWorker is test-only: it reports this machine's figures as the
// e2e suite's approved worker until ctx ends, as a worker reports its own,
// so afm serve itself has no test-only way in. It issues the machine a key
// of its own in the conductor's store, as approval would, and calls with
// it, never with the operator's token.
func reportWorker(ctx context.Context, o reportOptions) error {
	if o.Machine == "" || o.Conductor == "" || o.Store == "" {
		return errors.New("report a worker: -report, -conductor and -store are required")
	}
	key := rand.Text()
	if err := issueKey(ctx, o.Store, o.Machine, key); err != nil {
		return err
	}
	c, err := api.NewClient(o.Conductor, api.MachineToken(o.Machine, key), nil)
	if err != nil {
		return fmt.Errorf("report a worker: %w", err)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	stop := app.StartResourceReportsEvery(ctx, o.Machine, overridden{c: c, figures: o.Figures}, nil, o.Every, log)
	<-ctx.Done()
	stop()
	return nil
}

// issueKey gives machine key in the store, as approving it does, and has
// it serve every server when it was set to serve none, so its calls are
// taken.
func issueKey(ctx context.Context, path, machine, key string) error {
	st, err := store.Open(ctx, path)
	if err != nil {
		return fmt.Errorf("issue %s a key: %w", machine, err)
	}
	defer func() { _ = st.Close() }()
	m, err := st.MachineByName(ctx, machine)
	if err != nil {
		return fmt.Errorf("issue %s a key: %w", machine, err)
	}
	m.KeyHash = workerjoin.HashSecret(key)
	if len(m.Servers) == 0 {
		m.Servers = []string{store.AllServers}
	}
	if err := st.UpdateMachine(ctx, m); err != nil {
		return fmt.Errorf("issue %s a key: %w", machine, err)
	}
	return nil
}

// overridden sends each report with the figures the test's file sets.
type overridden struct {
	c       *api.Client
	figures string
}

func (s overridden) SendResources(ctx context.Context, r *workerproto.Resources) error {
	if err := overrideFrom(s.figures, r); err != nil {
		return err
	}
	return s.c.ReportResources(ctx, r) //nolint:wrapcheck // the client says what failed
}

// overrideFrom sets the figures the file at path names on r; no path or
// no file sets none, and the machine's name is never set.
func overrideFrom(path string, r *workerproto.Resources) error {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path) //nolint:gosec // G304: the e2e harness's own file
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the test figures: %w", err)
	}
	name := r.Machine
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(r); err != nil {
		return fmt.Errorf("read the test figures in %s: %w", path, err)
	}
	if r.Machine != name {
		r.Machine = name
		return fmt.Errorf("the test figures in %s may not rename the machine", path)
	}
	return nil
}
