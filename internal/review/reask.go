package review

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/runtime"
)

// maxReasks is how many times one round asks the reviewer again after a
// reply with no readable afm-review block. Such a reply is a fault of the
// reply, not of the build, and asking again mostly clears it.
const maxReasks = 3

// askReviewer runs the reviewer's turn and has read judge its reply. While
// read finds no valid afm-review block, the same reviewer is asked again,
// told what was wrong, up to maxReasks times. read is also given the
// unreadable replies before this one.
//
// The turns share one of the reviewer's slots and one limit, not counting
// the wait for the slot; capped is true only when the limit, and not ctx,
// ended them. A zero limit is no cap.
func (g *Gate) askReviewer(ctx context.Context, in Input, req runtime.Request, limit time.Duration,
	read func(reply string, earlier []string) error,
) (capped bool, err error) {
	release, err := in.takeSlot(ctx, req.Agent.Role)
	if err != nil {
		return false, fmt.Errorf("review %s: reviewer: %w", in.Key, err)
	}
	defer release()
	turnCtx := ctx
	if limit > 0 {
		var cancel context.CancelFunc
		turnCtx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	turn, prompt := g.agent.Start, req.Prompt
	var unreadable []string
	for {
		res, err := turn(turnCtx, req)
		if err != nil {
			if ctx.Err() == nil && errors.Is(turnCtx.Err(), context.DeadlineExceeded) {
				return true, nil
			}
			return false, fmt.Errorf("review %s: reviewer: %w", in.Key, err)
		}
		bad := read(res.Text, unreadable)
		if !errors.Is(bad, ErrNoReview) {
			return false, bad
		}
		unreadable = append(unreadable, res.Text)
		if len(unreadable) > maxReasks {
			return false, fmt.Errorf("review %s: %d unreadable replies in one round, the last: %w", in.Key, len(unreadable), bad)
		}
		slog.WarnContext(ctx, "review gate: unreadable reviewer reply, asking again", "ticket", in.Key, "reply", len(unreadable), "err", bad)
		turn, req.SessionID, req.Prompt = g.reask(res.SessionID, prompt, bad)
	}
}

type turnFunc func(context.Context, runtime.Request) (runtime.Result, error)

// reask is how the reviewer is asked again: its session resumed, or with
// none to resume, a new reviewer given the whole prompt.
func (g *Gate) reask(session, prompt string, bad error) (turnFunc, string, string) {
	if session == "" {
		return g.agent.Start, "", prompt + "\n" + reaskPrompt(bad)
	}
	return g.agent.Resume, session, reaskPrompt(bad)
}

// reaskPrompt tells a reviewer why its reply could not be read. It asks for
// the whole reply, as a gate skill's marker and what it could not run are
// read from the report around the block.
func reaskPrompt(bad error) string {
	return "afm could not read the last reply to this review: " + bad.Error() + ".\n" +
		"Reply again with your whole report, including anything you could not run, and end it with a complete block " +
		"fenced by " + reviewFence + " and ``` holding valid JSON with a \"findings\" list, as you were first asked.\n"
}
