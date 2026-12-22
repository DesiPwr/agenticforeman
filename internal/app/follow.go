package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/cli"
	"github.com/DesiPwr/agenticforeman/internal/docrepo"
	"github.com/DesiPwr/agenticforeman/internal/intake"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// FollowInterval is how often afm serve reads each followed document's
// repository, unless the server is given its own.
const FollowInterval = 30 * time.Minute

// followEvery is how often the server o starts reads followed documents.
func followEvery(o cli.ServeOptions) time.Duration {
	return cmp.Or(o.FollowEvery, FollowInterval)
}

// Follow starts following a document in a git working copy, then reads it
// once, so a path afm cannot fetch says so at once rather than at the next
// interval.
func (b *backend) Follow(ctx context.Context, r api.FollowRequest) (api.Followed, error) {
	path := filepath.Clean(r.Path)
	name := cmp.Or(strings.TrimSpace(r.Name), intake.NameOf(path))
	if err := intake.CheckName(name); err != nil {
		return api.Followed{}, fmt.Errorf("%w: %w", api.ErrInvalid, err)
	}
	format := intake.FormatOf(path)
	if _, err := intake.ReaderFor(format); err != nil {
		return api.Followed{}, fmt.Errorf("%w: %s: %w", api.ErrInvalid, path, err)
	}
	if err := docrepo.Check(ctx, path); err != nil {
		return api.Followed{}, fmt.Errorf("%w: %w", api.ErrInvalid, err)
	}
	repo, err := filepath.Abs(r.Repo)
	if err != nil {
		return api.Followed{}, fmt.Errorf("find the repo: %w", err)
	}
	f, err := b.st.CreateFollow(ctx, store.IntakeFollow{Path: path, Name: name, Epic: strings.TrimSpace(r.Epic), Format: format,
		Repo: repo, By: r.By, Existing: r.Existing})
	if errors.Is(err, store.ErrExists) {
		return api.Followed{}, fmt.Errorf("%w: %w", api.ErrConflict, err)
	}
	if err != nil {
		return api.Followed{}, err //nolint:wrapcheck // the store says what it was doing
	}
	b.followMu.Lock()
	b.checkFollow(ctx, f)
	b.followMu.Unlock()
	fs, err := b.Following(ctx)
	if err != nil {
		return api.Followed{}, err
	}
	for _, x := range fs {
		if x.ID == f.ID {
			return x, nil
		}
	}
	return api.Followed{}, fmt.Errorf("followed document %d: %w", f.ID, api.ErrNotFound)
}

// Following lists the documents afm follows, each with the version of it
// taken in last.
func (b *backend) Following(ctx context.Context) ([]api.Followed, error) {
	fs, err := b.st.ListFollows(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	out := make([]api.Followed, len(fs))
	for i, f := range fs {
		out[i] = toFollowed(f)
		latest, err := b.st.LatestIntake(ctx, f.Name)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err //nolint:wrapcheck // the store says what it was doing
		}
		out[i].Latest, out[i].LatestIntake = latest.Version, latest.ID
	}
	return out, nil
}

func toFollowed(f store.IntakeFollow) api.Followed {
	out := api.Followed{ID: f.ID, Path: f.Path, Name: f.Name, Epic: f.Epic, Repo: f.Repo, By: f.By, Created: f.CreatedAt,
		Error: f.Error, Unversioned: f.Unversioned}
	if !f.ReadAt.IsZero() {
		out.ReadAt = &f.ReadAt
	}
	if !f.CheckedAt.IsZero() {
		out.CheckedAt = &f.CheckedAt
	}
	return out
}

// startFollowing reads every followed document now and then every
// interval until the returned stop is called or ctx ends. The first read
// always runs, even if stop is called at once. stop does not cut a read
// short: it waits for the read in progress to finish, then returns. Only
// ctx ending cancels a read part way.
func (b *backend) startFollowing(ctx context.Context, interval time.Duration) (stop func()) {
	return b.follow(ctx, interval).stop
}

// following is startFollowing's loop. Asking it to stop and waiting for it
// are apart so a test can ask while a read is held and then let it run.
type following struct {
	stopping chan struct{}
	done     chan struct{}
	once     sync.Once
}

func (b *backend) follow(ctx context.Context, interval time.Duration) *following {
	f := &following{stopping: make(chan struct{}), done: make(chan struct{})}
	b.followEvery.Store(int64(interval))
	go func() {
		defer close(f.done)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			b.checkFollows(ctx)
			select {
			case <-ctx.Done():
				return
			case <-f.stopping:
				return
			case <-t.C:
			}
		}
	}()
	return f
}

// ask tells the loop to stop after the read in progress.
func (f *following) ask() { f.once.Do(func() { close(f.stopping) }) }

// stop asks the loop to stop and waits until it has.
func (f *following) stop() {
	f.ask()
	<-f.done
}

// checkFollows reads every followed document once, one at a time.
func (b *backend) checkFollows(ctx context.Context) {
	b.followMu.Lock()
	defer b.followMu.Unlock()
	fs, err := b.st.ListFollows(ctx)
	if err != nil {
		b.cfg.Log.Error("list followed documents", "err", err)
		return
	}
	for _, f := range fs {
		if ctx.Err() != nil {
			return
		}
		if !f.StoppedAt.IsZero() {
			continue
		}
		b.checkFollow(ctx, f)
		b.stopIfBuilt(ctx, f)
	}
}

// checkFollow reads one followed document, takes in a new version of it,
// and records how the read went. For an epic whose tickets existed before
// afm, it then picks up the tickets added to the epic in the tracker since.
func (b *backend) checkFollow(ctx context.Context, f store.IntakeFollow) {
	read, err := b.takeInFollowed(ctx, f)
	if err == nil && f.Existing {
		err = b.pickUpTickets(ctx, f)
	}
	if err != nil {
		read = store.FollowRead{Error: err.Error()}
		b.cfg.Log.Warn("read a followed document", "doc", f.Name, "path", f.Path, "err", err)
	}
	if err := b.st.RecordFollowRead(context.WithoutCancel(ctx), f.ID, read); err != nil {
		b.cfg.Log.Error("record a read of a followed document", "doc", f.Name, "err", err)
	}
}

// takeInFollowed fetches a followed document and compares the version it
// states with the one taken in last. A new version is taken in, as a delta
// of that one when there is one, and its review started; the same version
// with other text is reported, not taken in.
func (b *backend) takeInFollowed(ctx context.Context, f store.IntakeFollow) (store.FollowRead, error) {
	text, err := docrepo.Read(ctx, f.Path)
	if err != nil {
		return store.FollowRead{}, err //nolint:wrapcheck // it says what failed
	}
	reader, err := intake.ReaderFor(f.Format)
	if err != nil {
		return store.FollowRead{}, err //nolint:wrapcheck // it names the format
	}
	doc, err := reader.Read(text)
	if err != nil {
		return store.FollowRead{}, fmt.Errorf("read %s: %w", f.Path, err)
	}
	version := intake.Version(doc.Version)
	if version == "" {
		return store.FollowRead{}, fmt.Errorf("%s states no version", f.Path)
	}
	req := api.IntakeRequest{Name: f.Name, Epic: f.Epic, Format: f.Format, Text: string(text), Repo: f.Repo, By: "afm"}
	latest, err := b.st.LatestIntake(ctx, f.Name)
	switch {
	case errors.Is(err, store.ErrNotFound) && f.Existing:
		return store.FollowRead{}, b.takeInBaseline(ctx, req)
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return store.FollowRead{}, err //nolint:wrapcheck // the store says what it was doing
	case latest.Version == version && latest.Text == string(text):
		return store.FollowRead{}, nil
	case latest.Version == version:
		return store.FollowRead{Unversioned: version}, nil
	default:
		req.DeltaFrom = latest.Version
	}
	d, err := b.Intake(ctx, req)
	if err != nil {
		return store.FollowRead{}, fmt.Errorf("take in %s v%s: %w", f.Name, version, err)
	}
	if err := b.st.AddFollowNews(ctx, f.ID, d.ID); err != nil {
		return store.FollowRead{}, err //nolint:wrapcheck // the store says what it was doing
	}
	if d.Delta != nil && f.AutoApply {
		b.autoApply(ctx, d.ID)
	}
	if err := b.reviewFollowed(ctx, d, f.Repo); err != nil {
		b.cfg.Log.Warn("start review of a followed document's new version", "intake", d.ID, "err", err)
		if serr := b.setIntakeStage(ctx, d.ID, api.IntakeFailed, "review did not start: "+err.Error()); serr != nil {
			b.cfg.Log.Error("record intake failure", "intake", d.ID, "err", serr)
		}
	}
	return store.FollowRead{}, nil
}

// reviewFollowed starts work on a version taken in, in repo. A version
// taken in whole is reviewed and drafted, as afm intake draft would; a
// delta is reviewed on only its changed and added clauses, its changes
// being drafted already. It returns once the work has started; it runs on
// in the background, and the intake's status says how it goes.
func (b *backend) reviewFollowed(ctx context.Context, d api.IntakeDoc, repo string) error {
	if d.Delta == nil {
		_, err := b.IntakeDraft(ctx, d.ID, api.IntakeDraftRequest{Repo: repo})
		return err
	}
	job, err := b.prepareIntake(ctx, d.ID, api.IntakeDraftRequest{Repo: repo})
	if err != nil {
		return err
	}
	job.job.Clauses = changedOnly(job.job.Clauses, d.Delta)
	if len(job.job.Clauses) == 0 {
		return nil
	}
	jobCtx, err := b.startIntake(ctx, d.ID, api.IntakeReviewing)
	if err != nil {
		return err
	}
	job.job.OnEvent = b.intakeRecorder(jobCtx, d.ID)
	go func() {
		_, err := b.reviewIntake(jobCtx, job.rt, job.pack, job.doc, job.job)
		stage, failure := "", ""
		if err != nil {
			stage, failure = api.IntakeFailed, err.Error()
			b.cfg.Log.Error("review of a followed document's new version failed", "intake", d.ID, "err", err)
		}
		if err := b.finishIntake(context.WithoutCancel(jobCtx), d.ID, stage, failure); err != nil {
			b.cfg.Log.Error("record the end of an intake's review", "intake", d.ID, "err", err)
		}
	}()
	return nil
}

// changedOnly are the clauses of cs a delta changed or added.
func changedOnly(cs []intake.IndexedClause, d *api.IntakeDelta) []intake.IndexedClause {
	keep := map[string]bool{}
	for _, c := range d.Changed {
		keep[c.New.ID] = true
	}
	for _, c := range d.Added {
		keep[c.ID] = true
	}
	var out []intake.IndexedClause
	for _, c := range cs {
		if keep[c.ID] {
			out = append(out, c)
		}
	}
	return out
}

// followItems are the inbox's items about followed documents: each one
// changed without a new version, then each new version taken in that
// still needs a person, oldest first.
func (b *backend) followItems(ctx context.Context) ([]api.InboxItem, error) {
	fs, err := b.st.ListFollows(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	var out []api.InboxItem
	for _, f := range fs {
		if f.Unversioned == "" {
			continue
		}
		out = append(out, api.InboxItem{Kind: api.InboxDocument, Subject: f.Name,
			Text: fmt.Sprintf("%s changed without a new version: it still says v%s, so afm did not take it in. "+
				"Give it a new version line to have it taken in (%s).", f.Name, f.Unversioned, f.Path)})
	}
	news, err := b.st.FollowNews(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store says what it was doing
	}
	for _, n := range news {
		v, open, err := b.versionNews(ctx, n.IntakeID)
		if err != nil {
			return nil, err
		}
		if open {
			out = append(out, api.InboxItem{Kind: api.InboxDocument, Subject: v.Doc, Intake: n.IntakeID, Version: &v,
				Text: newsText(n.IntakeID, v)})
		}
	}
	return out, nil
}

// versionNews is what a version taken in from a followed document
// brought, and whether it still needs a person: its review at work or
// failed, a question open, a proposal undecided, a report that proposes
// nothing not seen yet or, taken in whole, not drafted yet.
func (b *backend) versionNews(ctx context.Context, id int64) (api.VersionNews, bool, error) {
	st, err := b.IntakeStatus(ctx, id)
	if err != nil {
		return api.VersionNews{}, false, err
	}
	d, err := b.st.GetIntake(ctx, id)
	if err != nil {
		return api.VersionNews{}, false, apiErr(err)
	}
	v := api.VersionNews{Doc: d.Name, Version: d.Version, From: d.DeltaFrom, Questions: st.Open}
	if st.Stage == api.IntakeReviewing || st.Stage == api.IntakeDrafting || st.Stage == api.IntakeFailed {
		v.Stage = st.Stage
	}
	if d.DeltaFrom == "" {
		v.Added = d.Clauses
		return v, st.Stage != api.IntakeDrafted, nil
	}
	dl, err := b.IntakeDelta(ctx, id)
	if err != nil {
		return api.VersionNews{}, false, err
	}
	v.Changed, v.Added, v.Removed = len(dl.Changed), len(dl.Added), len(dl.Removed)
	pending := 0
	for _, p := range dl.Proposals {
		if p.State == store.ProposalProposed {
			pending++
		}
		switch p.Kind {
		case intake.ProposeEdit:
			v.Edits++
		case intake.ProposeTicket:
			v.Tickets++
		}
	}
	v.Report = dl.Report
	_, decided, err := b.versionRecord(ctx, id)
	if err != nil {
		return api.VersionNews{}, false, err
	}
	unseen := len(dl.Proposals) == 0 && len(dl.Report) > 0 && !decided
	return v, v.Stage != "" || v.Questions > 0 || pending > 0 || unseen, nil
}

// newsText says what a new version brought and where to see it.
func newsText(id int64, v api.VersionNews) string {
	head := fmt.Sprintf("%s v%s was taken in whole as intake %d: %s", v.Doc, v.Version, id, count(v.Added, "clause", "clauses"))
	// A version taken in by following records the follow's repo.
	see := fmt.Sprintf("draft it with afm intake draft %d", id)
	if v.From != "" {
		head = fmt.Sprintf("%s v%s was taken in as intake %d, a delta of v%s: %d changed, %d added, %d removed clauses; %s, %s",
			v.Doc, v.Version, id, v.From, v.Changed, v.Added, v.Removed,
			count(v.Edits, "proposed edit", "proposed edits"), count(v.Tickets, "proposed new ticket", "proposed new tickets"))
		see = fmt.Sprintf("see its proposals with afm intake proposals %d", id)
	}
	parts := []string{head, count(v.Questions, "open question", "open questions")}
	switch v.Stage {
	case api.IntakeReviewing, api.IntakeDrafting:
		parts = append(parts, "review is running")
	case api.IntakeFailed:
		parts = append(parts, "review failed")
	}
	return strings.Join(parts, "; ") + fmt.Sprintf(". See it with afm intake show %d and afm intake status %d; %s.", id, id, see) +
		reportText(v.Report)
}

// decideVersion is a person's one decision on a new version: approve does
// what its report recommends, dismiss closes every change with their reason.
func (b *backend) decideVersion(ctx context.Context, id int64, option, reason, by string) (string, error) {
	d, err := b.st.GetIntake(ctx, id)
	if err != nil {
		return "", apiErr(err)
	}
	var said string
	switch option {
	case "approve":
		said, err = b.approveVersion(ctx, d, by)
	case "dismiss":
		said, err = b.dismissVersion(ctx, d, by, reason)
	default:
		err = fmt.Errorf("a new version takes approve or dismiss, not %q: %w", option, api.ErrInvalid)
	}
	if err != nil {
		return "", err
	}
	if _, err := b.st.AppendIntakeEvent(ctx, store.IntakeEvent{IntakeID: id, Kind: eventVersionDecided, Subject: by, Body: said}); err != nil {
		return "", err //nolint:wrapcheck // the store says what it was doing
	}
	return said, nil
}

// approveVersion approves every open change of d and says what came of it.
func (b *backend) approveVersion(ctx context.Context, d store.IntakeDoc, by string) (string, error) {
	a, err := b.approveDoc(ctx, d, by)
	if err != nil {
		return "", err
	}
	said := fmt.Sprintf("approved %s v%s", d.Name, d.Version)
	if len(a.created) > 0 {
		said += ", creating " + strings.Join(a.created, ", ")
	}
	if rest := append(a.problems, a.notes...); len(rest) > 0 {
		said += ": " + strings.Join(rest, "; ")
	}
	return said, nil
}

// dismissVersion dismisses every open change of d with the person's reason.
func (b *backend) dismissVersion(ctx context.Context, d store.IntakeDoc, by, reason string) (string, error) {
	ps, err := b.st.IntakeProposals(ctx, d.ID)
	if err != nil {
		return "", apiErr(err)
	}
	for _, p := range ps {
		if p.State != store.ProposalProposed {
			continue
		}
		if err := b.dismiss(ctx, d.Epic, p, by, reason); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("dismissed %s v%s: %s", d.Name, d.Version, reason), nil
}

// count is n with the noun that fits it.
func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
