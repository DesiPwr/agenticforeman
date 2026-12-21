package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkoutput"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/testcmd"
)

// WithDocker returns s running in-stack tests on d instead of the docker
// CLI.
func (s *Server) WithDocker(d sandbox.Docker) *Server {
	c := *s
	c.docker = d
	return &c
}

// WithAdmit returns s holding each in-stack test until a admits it, as the
// conductor's check queue does every in-stack check.
func (s *Server) WithAdmit(a sandbox.Admitter) *Server {
	c := *s
	c.admit = a
	return &c
}

type stackTestArgs struct {
	Test    string `json:"test"`
	Package string `json:"package"`
}

// stackTest runs one test inside the caller's ticket's stack. Everything but
// the test name and package comes from the conductor's record of the stack,
// so the agent chooses no command, compose file or project, and never runs
// docker itself.
func stackTest(ctx context.Context, s *Server, a stackTestArgs) (any, error) {
	if err := need("test", a.Test, "package", a.Package); err != nil {
		return nil, err
	}
	if s.id.Ticket == "" {
		return nil, errors.New("you are not working on a ticket")
	}
	st, err := s.stackStatus(ctx)
	if err != nil {
		return nil, err
	}
	cmd, err := stackTestCommand(st, a)
	if err != nil {
		return nil, err
	}
	// The queue's wait comes before the test's timeout starts.
	done, err := sandbox.Admit(ctx, s.admit, s.id.Ticket, "test "+a.Test)
	if err != nil {
		return nil, err //nolint:wrapcheck // it names the test
	}
	var rc sandbox.CheckRun
	mark := checkoutput.Running{Check: "test " + a.Test, Timeout: cmp.Or(st.Timeout, 30*time.Minute)}
	s.watch(ctx, st.Dir, mark, func() {
		rc = runStackTest(ctx, s.docker, st, a, cmd, s.id.Role)
	})
	done(ctx, rc)
	if err := s.appendEvent(ctx, sandbox.EventStackCheck, s.id.Ticket, rc); err != nil {
		return nil, err
	}
	return rc, nil
}

// StackTest runs one test inside a ticket's stack, recorded as st, as the
// stack_test tool does, for an agent of role by: a worker machine answers
// its agents' stack_test with it, in the stack it brought up for the
// ticket, rather than the conductor, which has no such stack.
// args are the tool's arguments; d nil is the docker CLI. The test waits
// for admit, the conductor's check queue, before it runs.
func StackTest(ctx context.Context, d sandbox.Docker, admit sandbox.Admitter, st sandbox.StackStatus, args json.RawMessage,
	by string,
) (sandbox.CheckRun, error) {
	var a stackTestArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return sandbox.CheckRun{}, fmt.Errorf("bad arguments: %w", err)
	}
	if err := need("test", a.Test, "package", a.Package); err != nil {
		return sandbox.CheckRun{}, err
	}
	if err := usableStack(st, "the ticket"); err != nil {
		return sandbox.CheckRun{}, err
	}
	cmd, err := stackTestCommand(st, a)
	if err != nil {
		return sandbox.CheckRun{}, err
	}
	// The queue's wait comes before the test's timeout starts.
	done, err := sandbox.Admit(ctx, admit, st.Project, "test "+a.Test)
	if err != nil {
		return sandbox.CheckRun{}, err //nolint:wrapcheck // it names the test
	}
	rc := runStackTest(ctx, d, st, a, cmd, by)
	done(ctx, rc)
	return rc, nil
}

// stackTestCommand is the run's one-test command filled with a's test.
func stackTestCommand(st sandbox.StackStatus, a stackTestArgs) (string, error) {
	tmpl, err := testcmd.Parse(st.TestCommand)
	if err != nil {
		return "", fmt.Errorf("the run has no in-stack one-test command: %w", err)
	}
	cmd, err := tmpl.Fill(a.Test, a.Package)
	if err != nil {
		return "", fmt.Errorf("want %s: %w", tmpl.Example(), err)
	}
	return cmd, nil
}

func runStackTest(ctx context.Context, d sandbox.Docker, st sandbox.StackStatus, a stackTestArgs, cmd, by string) sandbox.CheckRun {
	if d == nil {
		d = sandbox.CLI()
	}
	rc := sandbox.RunCheck(ctx, d, st, "test "+a.Test, cmd, cmp.Or(st.Timeout, 30*time.Minute), time.Now)
	rc.By = by
	return rc
}

// stackStatus is the conductor's last record of the ticket's stack, which
// must be up with a check runner.
func (s *Server) stackStatus(ctx context.Context) (sandbox.StackStatus, error) {
	evs, err := s.st.ListSubjectEvents(ctx, s.id.RunID, s.id.Ticket, sandbox.EventStack)
	if err != nil {
		return sandbox.StackStatus{}, err //nolint:wrapcheck // store errors say what failed
	}
	if len(evs) == 0 {
		return sandbox.StackStatus{}, fmt.Errorf("ticket %s has no stack", s.id.Ticket)
	}
	var st sandbox.StackStatus
	if err := json.Unmarshal([]byte(evs[len(evs)-1].Body), &st); err != nil {
		return sandbox.StackStatus{}, fmt.Errorf("read ticket %s's stack: %w", s.id.Ticket, err)
	}
	if err := usableStack(st, "ticket "+s.id.Ticket); err != nil {
		return sandbox.StackStatus{}, err
	}
	return st, nil
}

// usableStack says why a test cannot run in st, the stack of whose: it is
// not up, or has no check runner.
func usableStack(st sandbox.StackStatus, whose string) error {
	switch {
	case st.Health != sandbox.HealthHealthy:
		return fmt.Errorf("%s's stack is %s, not up", whose, st.Health)
	case !st.InStack:
		return errors.New("the run has no in-stack check runner")
	}
	return nil
}
