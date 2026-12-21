package hub

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/checkrun"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

type runCheckArgs struct {
	Check       string `json:"check"`
	Test        string `json:"test"`
	Package     string `json:"package"`
	TestCommand string `json:"test_command"`
	Repeat      int    `json:"repeat"`
}

// runCheck asks the conductor to run one of the run's checks, or one test
// with the one-test command it names, as many times as it asks, and waits
// for the result. The conductor runs it, not this process, so the check
// goes on if the agent's session ends; asking again then waits on the same
// run, and a result nobody waits for goes to the agent's inbox.
func runCheck(ctx context.Context, s *Server, a runCheckArgs) (any, error) {
	switch {
	case s.id.Ticket == "":
		return nil, errors.New("you are not working on a ticket")
	case a.Check != "" && (a.Test != "" || a.Package != ""):
		return nil, errors.New("give a check, or a test and its package, not both")
	case a.Check == "" && (a.Test == "" || a.Package == ""):
		return nil, errors.New("give a check, or test and package")
	case a.Check != "" && a.TestCommand != "":
		return nil, errors.New("test_command picks the one-test command for a test: give a test and its package, not a check")
	case a.Repeat < 0:
		return nil, fmt.Errorf("repeat must be 1 or more, not %d", a.Repeat)
	}
	q := checkrun.Request{Check: a.Check, Test: a.Test, Package: a.Package, TestCommand: a.TestCommand, Repeat: a.Repeat,
		Agent: s.id.Agent, By: s.id.Role}
	id, err := checkrun.Pending(ctx, s.st, s.id.RunID, s.id.Ticket, q, time.Now())
	if err != nil {
		return nil, err //nolint:wrapcheck // checkrun errors say what failed
	}
	if id == 0 {
		e, err := s.appendEventID(ctx, checkrun.EventRequested, s.id.Ticket, q)
		if err != nil {
			return nil, err
		}
		id = e
	}
	if s.checkWaiting != nil {
		s.checkWaiting(id)
	}
	res, err := s.awaitCheck(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := s.appendEvent(ctx, checkrun.EventDelivered, s.id.Ticket, checkrun.Delivered{Request: id}); err != nil {
		return nil, err
	}
	return res, nil
}

// awaitCheck waits for request id's result. A request the conductor has
// not started within checkStart, or not finished a minute past its
// timeout, has no conductor running it.
func (s *Server) awaitCheck(ctx context.Context, id int64) (checkrun.Result, error) {
	poll := cmp.Or(s.checkPoll, time.Second)
	deadline := time.Now().Add(cmp.Or(s.checkStart, 30*time.Second))
	started, last := false, time.Now()
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		res, done, err := checkrun.Finished(ctx, s.st, s.id.RunID, s.id.Ticket, id)
		if err != nil || done {
			return res, err //nolint:wrapcheck // checkrun errors say what failed
		}
		if !started {
			if started, deadline, err = s.checkStarted(ctx, id, deadline); err != nil {
				return checkrun.Result{}, err
			}
		} else if deadline, err = s.queueWait(ctx, id, deadline, last); err != nil {
			return checkrun.Result{}, err
		}
		last = time.Now()
		if time.Now().After(deadline) {
			return checkrun.Result{}, s.notRunning(started)
		}
		select {
		case <-ctx.Done():
			return checkrun.Result{}, fmt.Errorf("stopped waiting for the check, which goes on: ask again to wait for it, "+
				"or read its result in your inbox: %w", ctx.Err())
		case <-t.C:
		}
	}
}

// checkStarted reports whether request id has started, and the deadline
// for its result then: a minute past its timeout. Until it starts the
// deadline stays as it was.
func (s *Server) checkStarted(ctx context.Context, id int64, deadline time.Time) (bool, time.Time, error) {
	st, ok, err := checkrun.StartedOf(ctx, s.st, s.id.RunID, s.id.Ticket, id)
	if err != nil || !ok {
		return false, deadline, err //nolint:wrapcheck // checkrun errors say what failed
	}
	return true, time.Now().Add(st.Timeout + cmp.Or(s.checkSlack, time.Minute)), nil
}

// queueWait is the deadline for request id's result moved on by the time
// since last when its check waits in the conductor's check queue: a wait
// for room is no part of the check's timeout.
func (s *Server) queueWait(ctx context.Context, id int64, deadline, last time.Time) (time.Time, error) {
	waiting, err := checkrun.Queuing(ctx, s.st, s.id.RunID, s.id.Ticket, id)
	if err != nil || !waiting {
		return deadline, err //nolint:wrapcheck // checkrun errors say what failed
	}
	return deadline.Add(time.Since(last)), nil
}

func (s *Server) notRunning(started bool) error {
	if started {
		return errors.New("the check ran past its timeout with no result: afm's conductor may have stopped")
	}
	return errors.New("afm did not start the check: no conductor is running checks for this run")
}

// appendEventID is appendEvent returning the event's id.
func (s *Server) appendEventID(ctx context.Context, kind, subject string, v any) (int64, error) {
	body, err := jsonBody(kind, v)
	if err != nil {
		return 0, err
	}
	e, err := s.st.AppendEvent(ctx, store.Event{RunID: s.id.RunID, Kind: kind, Subject: subject, Body: body})
	return e.ID, err //nolint:wrapcheck // store errors say what failed
}
