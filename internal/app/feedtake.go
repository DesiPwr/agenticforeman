package app

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

// feedKeep is how long a finished ticket's sandbox is kept before gc
// reclaims it, as afm gc keeps it by default.
const feedKeep = 7 * 24 * time.Hour

// TakeFeedOption takes option on a feed item now, through the same call the
// CLI makes for it, and says what it did. The API server has checked the
// option is the item's and the text is what it takes.
func (b *backend) TakeFeedOption(ctx context.Context, it api.FeedItem, option, text, by string) (string, error) {
	run := api.RunRef(it.Run)
	switch it.Kind {
	case "decision":
		d, err := b.AnswerDecision(ctx, it.Decision, api.AnswerOptions{Option: option, Note: text, By: by})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("decided option %d of decision %d", d.Answer, d.ID), nil
	case api.InboxAnswerNotApplied:
		if _, err := b.MarkDecisionApplied(ctx, it.Decision, api.AppliedOptions{Note: text, By: by}); err != nil {
			return "", err
		}
		return fmt.Sprintf("marked decision %d applied by hand", it.Decision), nil
	case api.InboxCriteriaEdit:
		return b.takeCriteriaEdit(ctx, it, option, by)
	case "plan":
		return b.takePlan(ctx, run, option, text, by)
	case "merge":
		res, err := b.Merge(ctx, run, it.Ticket, api.MergeOptions{By: by})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("merged %s's pull request #%d", res.Ticket, res.PR), nil
	case "review":
		if err := b.RequestApproval(ctx, run, it.Ticket, text); err != nil {
			return "", err
		}
		return fmt.Sprintf("asked %s to approve %s's pull request", text, it.Ticket), nil
	case "held", "stalled", "tracker":
		return b.takeHold(ctx, it, option, text, by)
	case "question", "message":
		return b.reply(ctx, it, text)
	case api.InboxPinned:
		return b.takeUnpin(ctx, it, by)
	case api.InboxDisk, api.InboxLowDisk:
		return b.feedGC(ctx, it.Run)
	case api.InboxMachineSlots:
		return b.takeMachineSlots(ctx, it, option, by)
	case inboxStaleImage:
		return b.rebuildImage(ctx, it)
	case api.InboxDocument:
		news, err := b.followItems(ctx)
		if err != nil {
			return "", err
		}
		i := slices.IndexFunc(news, func(n api.InboxItem) bool { return api.FeedID(n) == it.ID })
		if i < 0 || news[i].Intake == 0 {
			return "", fmt.Errorf("feed item %q is not a new version waiting: %w", it.ID, api.ErrNotFound)
		}
		return b.decideVersion(ctx, news[i].Intake, option, text, by)
	}
	return "", fmt.Errorf("a %s item takes no option here: %w", it.Kind, api.ErrInvalid)
}

// takeCriteriaEdit marks a pending criteria edit made, or tries it again,
// as afm inbox made and retry do.
func (b *backend) takeCriteriaEdit(ctx context.Context, it api.FeedItem, option, by string) (string, error) {
	_, after, _ := strings.Cut(it.ID, ":")
	id, err := strconv.ParseInt(after, 10, 64)
	if err != nil {
		return "", fmt.Errorf("feed item %q names no criteria edit: %w", it.ID, api.ErrInvalid)
	}
	call, did := b.MarkCriteriaEditMade, "marked %s's criteria edit made"
	if option == "retry" {
		call, did = b.RetryCriteriaEdit, "edited %s's criteria"
	}
	res, err := call(ctx, id, by)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(did, res.Ticket), nil
}

func (b *backend) takePlan(ctx context.Context, run api.RunRef, option, text, by string) (string, error) {
	var err error
	switch option {
	case "approve":
		_, err = b.ApprovePlan(ctx, run, by)
	case optionApproveSplit:
		_, err = b.ApprovePlanSplit(ctx, run, by, api.SplitWith)
		option = "approve"
	case optionApproveAsPlanned:
		_, err = b.ApprovePlanSplit(ctx, run, by, api.SplitWithout)
		option = "approve"
	case "reject":
		_, err = b.RejectPlan(ctx, run, by, text)
	default:
		_, err = b.DismissPlan(ctx, run, by, text)
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s run %d's plan", pastTense(option), run), nil
}

func pastTense(option string) string {
	if strings.HasSuffix(option, "e") {
		return option + "d"
	}
	return option + "ed"
}

// takeHold resumes a held or stalled ticket, or dismisses its item, or a
// run's stopped tracker filing, as afm resume and afm inbox dismiss do.
func (b *backend) takeHold(ctx context.Context, it api.FeedItem, option, text, by string) (string, error) {
	if option == "resume" {
		res, err := b.Resume(ctx, api.RunRef(it.Run), it.Ticket, api.ResumeOptions{Note: text, By: by})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("resumed %s%s", res.Ticket, nextOf(res)), nil
	}
	id := heldID(it.Run, it.Ticket)
	if it.Kind == "tracker" {
		id = filingItemID(it.Run)
	}
	if _, err := b.DismissInbox(ctx, id, api.DismissOptions{Reason: text, By: by}); err != nil {
		return "", err
	}
	return "dismissed: " + text, nil
}

func nextOf(r api.ResumeResult) string {
	if r.Next == "" {
		return ""
	}
	return ": " + r.Next
}

// reply sends the text to the agent who wrote to the operator and answers
// their message, as afm reply does.
func (b *backend) reply(ctx context.Context, it api.FeedItem, text string) (string, error) {
	_, id, _ := strings.Cut(it.ID, ":")
	var n int64
	if _, err := fmt.Sscan(id, &n); err != nil {
		return "", fmt.Errorf("feed item %q names no message: %w", it.ID, api.ErrInvalid)
	}
	m, err := b.Reply(ctx, api.RunRef(it.Run), n, api.SayOptions{Body: text})
	if err != nil {
		return "", err
	}
	return "replied to " + m.To, nil
}

// feedGC reclaims finished sandboxes of the repo run builds in, as afm gc
// does from that repo's clone.
func (b *backend) feedGC(ctx context.Context, runID int64) (string, error) {
	r, err := b.st.GetRun(ctx, runID)
	if err != nil {
		return "", apiErr(err)
	}
	projects, err := b.Projects(ctx)
	if err != nil {
		return "", err
	}
	_, repo, ok := keptRepo(projects, r.Repo)
	if !ok {
		return "", fmt.Errorf("no kept project holds %s, so afm does not know its clone; run afm gc in it: %w", r.Repo, api.ErrConflict)
	}
	res, err := b.GC(ctx, api.GCOptions{Repo: repo.Repo, Worktrees: repo.Worktrees, Base: repo.Base, Remote: repo.Remote, Keep: feedKeep})
	if err != nil {
		return "", err
	}
	if len(res.Removed) == 0 {
		return "nothing to clean up", nil
	}
	return "removed leftovers of " + strings.Join(res.Removed, ", "), nil
}
