package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// Hook events afm serves, as `afm hook <event>` names them. The Claude CLI
// runs them from the agent's settings.
const (
	HookPreToolUse  = "pre-tool-use"
	HookPostToolUse = "post-tool-use"
	HookStop        = "stop"
	// HookPostToolUseFailure runs on a failed shell command, where the CLI
	// runs it instead of PostToolUse, and on a builder's failed MCP calls
	// when its pack gives it tools of the operator's servers.
	HookPostToolUseFailure = "post-tool-use-failure"
)

// Events the hooks write. The text a hook hands an agent never shows in
// stream-json, so the event log is the only record of it.
const (
	EventEditBlocked = "edit_blocked"
	EventDelivered   = "delivered"
	EventStopBlocked = "stop_blocked"
	EventStopAllowed = "stop_allowed"
	EventStopGaveUp  = "stop_gave_up"
	EventPaused      = "paused"
)

// MaxStopBlocks is how many times in a row the Stop hook holds an agent on an
// open blocking message. After that the agent may stop and the conductor
// stalls its ticket, rather than looping on an agent that will not act.
const MaxStopBlocks = 3

// editTools are the tools that write files. A shell command can write one
// too, which the push check catches (docs/design.md, Shared surfaces).
var editTools = []string{"Edit", "Write", "MultiEdit", "NotebookEdit"}

// HookInput is the part of the CLI's hook input afm reads.
type HookInput struct {
	ToolName  string `json:"tool_name"`
	ToolUseID string `json:"tool_use_id"`
	ToolInput struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
		Command      string `json:"command"`
	} `json:"tool_input"`
	Cwd string `json:"cwd"`
	// TranscriptPath is the CLI's transcript of the agent's session.
	TranscriptPath string `json:"transcript_path"`
	// ToolResponse is what a call returned, on PostToolUse; Error is why a
	// call failed, on PostToolUseFailure.
	ToolResponse json.RawMessage `json:"tool_response"`
	Error        string          `json:"error"`
}

// HookOutput is what a hook prints. The zero value prints nothing, which lets
// the CLI go ahead.
type HookOutput struct {
	Decision string        `json:"decision,omitempty"`
	Reason   string        `json:"reason,omitempty"`
	Specific *hookSpecific `json:"hookSpecificOutput,omitempty"`
}

type hookSpecific struct {
	HookEventName            string `json:"hookEventName"`
	PermissionDecision       string `json:"permissionDecision,omitempty"`
	PermissionDecisionReason string `json:"permissionDecisionReason,omitempty"`
	AdditionalContext        string `json:"additionalContext,omitempty"`
}

// Hook answers one hook call: it reads the CLI's input from r and writes its
// decision to w. root is the agent's worktree, which surface paths are
// relative to.
func (s *Server) Hook(ctx context.Context, event, root string, r io.Reader, w io.Writer) error {
	var in HookInput
	if err := json.NewDecoder(r).Decode(&in); err != nil {
		return fmt.Errorf("hook %s: read input: %w", event, err)
	}
	var out HookOutput
	var err error
	switch event {
	case HookPreToolUse:
		out = s.preToolUse(ctx, root, in)
	case HookPostToolUse:
		s.builderWrote(ctx, root, in)
		out, err = s.postToolUse(ctx, in)
	case HookPostToolUseFailure:
		s.builderWrote(ctx, root, in)
		out = s.toolFailed(ctx, in)
	case HookStop:
		out, err = s.stop(ctx)
	default:
		return fmt.Errorf("hook: unknown event %q", event)
	}
	if err != nil {
		return fmt.Errorf("hook %s: %w", event, err)
	}
	if out == (HookOutput{}) {
		return nil
	}
	if err := json.NewEncoder(w).Encode(out); err != nil {
		return fmt.Errorf("hook %s: write output: %w", event, err)
	}
	return nil
}

// preToolUse holds a paused consumer at any tool call but the hub's, and
// blocks an edit inside a surface the agent's ticket holds no lease on. Both
// fail closed: a call it cannot check is blocked too.
func (s *Server) preToolUse(ctx context.Context, root string, in HookInput) HookOutput {
	if out, paused := s.paused(ctx, in.ToolName); paused {
		return out
	}
	if out, refused := s.badTestCommand(in); refused {
		return out
	}
	if out, refused := s.qaCommand(in); refused {
		return out
	}
	if out, refused := s.reviewerWrite(ctx, root, in); refused {
		return out
	}
	if out, refused := s.checkOutputCommit(ctx, root, in); refused {
		return out
	}
	if out, held := s.beforeCommand(ctx, root, in); held {
		return out
	}
	if !slices.Contains(editTools, in.ToolName) {
		return HookOutput{}
	}
	if out, refused := s.readOnlyEdit(ctx, root, in); refused {
		return out
	}
	rel, ok := repoPath(root, in)
	if !ok {
		return HookOutput{}
	}
	surface, held, err := unleased(ctx, s.st, s.id.RunID, s.id.Ticket, rel)
	if err != nil {
		return deny(fmt.Sprintf("afm could not check leases for %s, so the edit is blocked: %v", rel, err))
	}
	if surface == "" {
		s.touch(ctx, held)
		return HookOutput{}
	}
	holder := "ticket " + s.id.Ticket
	if s.id.Ticket == "" {
		holder = "agent " + s.id.Agent + ", which has no ticket to hold a lease,"
	}
	reason := fmt.Sprintf("afm blocked this edit: %s is inside the surface %q, and %s holds no lease on it. "+
		"Claim the surface with the hub's claim tool and wait for the grant, or ask the architect.", rel, surface, holder)
	body := map[string]string{"agent": s.id.Agent, "ticket": s.id.Ticket, "tool": in.ToolName, "path": rel, "surface": surface}
	if err := s.appendEvent(ctx, EventEditBlocked, surface, body); err != nil {
		reason += " (afm could not log this: " + err.Error() + ")"
	}
	return deny(reason)
}

// badTestCommand denies a QA shell command that starts as the run's one-test
// command but is not exactly it: QA's tool pattern can only match the start,
// and the rest could add a flag that writes a file or runs a program.
func (s *Server) badTestCommand(in HookInput) (HookOutput, bool) {
	if s.id.Role != RoleQA || s.testCmd.IsZero() || in.ToolName != "Bash" || !s.testCmd.Covers(in.ToolInput.Command) {
		return HookOutput{}, false
	}
	if err := s.testCmd.Check(in.ToolInput.Command); err != nil {
		return deny(fmt.Sprintf("afm refused this test command: %v. Run one test as %s, with nothing after it.",
			err, s.testCmd.Example())), true
	}
	return HookOutput{}, false
}

// allow lets a tool call run without Claude Code's own permission rules,
// for a call afm has checked in full.
func allow() HookOutput {
	return HookOutput{Specific: &hookSpecific{HookEventName: "PreToolUse", PermissionDecision: "allow",
		PermissionDecisionReason: "afm checked each command in it against the gate's granted commands"}}
}

func deny(reason string) HookOutput {
	return HookOutput{Specific: &hookSpecific{HookEventName: "PreToolUse", PermissionDecision: "deny", PermissionDecisionReason: reason}}
}

// repoPath returns the edited file's path relative to root, slash-separated,
// or false when there is none or it lies outside root, where no surface is.
func repoPath(root string, in HookInput) (string, bool) {
	p := in.ToolInput.FilePath
	if p == "" {
		p = in.ToolInput.NotebookPath
	}
	if p == "" {
		return "", false
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(in.Cwd, p)
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, p)
		}
	}
	// One directory can be spelled two ways (on macOS /var is /private/var);
	// compare real paths, or a leased surface would be silently open.
	rel, err := filepath.Rel(resolved(root), resolved(p))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// resolved follows symlinks in the longest part of p that exists, so a file
// not created yet still resolves through its real parent directories.
func resolved(p string) string {
	p = filepath.Clean(p)
	rest := ""
	for cur := p; ; {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// paused denies the call when the agent's ticket has an open contract
// pause, unless it is a hub tool: the agent needs those to read the new
// contract and to acknowledge. Only a builder is paused: the gate's
// reviewer may not acknowledge, and the builder adapts what it reviews.
func (s *Server) paused(ctx context.Context, tool string) (HookOutput, bool) {
	if s.id.Ticket == "" || s.id.Role != RoleBuilder || strings.HasPrefix(tool, ToolPrefix) {
		return HookOutput{}, false
	}
	open, err := s.st.OpenPauses(ctx, s.id.RunID, s.id.Ticket)
	if err != nil {
		return deny(fmt.Sprintf("afm could not check for contract changes, so this call is blocked: %v", err)), true
	}
	if len(open) == 0 {
		return HookOutput{}, false
	}
	var b strings.Builder
	b.WriteString("afm paused this call: a contract you build against changed.\n")
	for _, p := range open {
		fmt.Fprintf(&b, "Message %d: %s\n", p.MessageID, p.Body)
	}
	b.WriteString("Adapt to the new version, then acknowledge each message with the hub's ack tool (its message id) to carry on.")
	reason := b.String()
	body := map[string]any{"agent": s.id.Agent, "ticket": s.id.Ticket, "tool": tool, "pauses": open}
	if err := s.appendEvent(ctx, EventPaused, s.id.Ticket, body); err != nil {
		reason += " (afm could not log this: " + err.Error() + ")"
	}
	return deny(reason), true
}

// touch records an edit under each lease in ids, so it does not expire as
// idle. A failure only shortens a lease's life, so it does not block the edit.
func (s *Server) touch(ctx context.Context, ids []int64) {
	for _, id := range ids {
		_ = s.st.TouchLease(ctx, s.id.RunID, id)
	}
}

// unleased returns the first surface covering rel that ticket holds no
// granted lease on, or "" when the edit may go ahead; and the ticket's leases
// covering rel. An empty ticket holds no lease.
func unleased(ctx context.Context, st *store.Store, runID int64, ticket, rel string) (string, []int64, error) {
	v, err := ticketSurfaces(ctx, st, runID, ticket)
	if err != nil {
		return "", nil, err
	}
	if v.free, err = fixRoundSurfaces(ctx, st, runID, ticket); err != nil {
		return "", nil, err
	}
	surface, held := v.firstUnleased(ticket, rel, grantedNow)
	return surface, held, nil
}

// fixRoundSurfaces are the surfaces a ticket with an open pull request may
// edit with no lease: those it produces. Its fix rounds start
// without leases, so they never wait on a surface they may not touch; the
// conductor leases what the fix touched before it pushes, waiting then if
// another ticket holds it. Keyed by SurfaceRef; none for a first build.
func fixRoundSurfaces(ctx context.Context, st *store.Store, runID int64, ticket string) (map[string]bool, error) {
	if ticket == "" {
		return nil, nil
	}
	t, err := st.GetTicket(ctx, runID, ticket)
	if errors.Is(err, store.ErrNotFound) || t.PR == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // store errors say what failed
	}
	produced, err := st.ProducedSurfaces(ctx, runID, ticket)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	free := map[string]bool{}
	for _, ts := range produced {
		free[store.SurfaceRef(ts.Repo, ts.Surface)] = true
	}
	return free, nil
}

// repoSurfaces are the surfaces of one repo in a run, which are the only
// ones its files can be inside, and the run's leases.
type repoSurfaces struct {
	surfaces []store.Surface
	leases   []store.Lease
	multi    bool            // the run holds several repos, so surfaces show as repo:name
	free     map[string]bool // surfaces needing no lease, by SurfaceRef
}

// ticketSurfaces reads the surfaces of the repo ticket is built in (the
// run's repo for no ticket) and the run's leases. A file is a path in the
// ticket's repo, so another repo's surface never covers it, whatever its
// patterns.
func ticketSurfaces(ctx context.Context, st *store.Store, runID int64, ticket string) (repoSurfaces, error) {
	repo, err := st.TicketRepo(ctx, runID, ticket)
	if err != nil {
		return repoSurfaces{}, err //nolint:wrapcheck // store errors say what failed
	}
	all, err := st.ListSurfaces(ctx, runID)
	if err != nil {
		return repoSurfaces{}, err //nolint:wrapcheck // as above
	}
	leases, err := st.ListLeases(ctx, runID)
	if err != nil {
		return repoSurfaces{}, err //nolint:wrapcheck // as above
	}
	multi, err := st.MultiRepo(ctx, runID)
	if err != nil {
		return repoSurfaces{}, err //nolint:wrapcheck // as above
	}
	mine := slices.DeleteFunc(all, func(sf store.Surface) bool { return sf.Repo != repo })
	return repoSurfaces{surfaces: mine, leases: leases, multi: multi}, nil
}

// grantedNow lets an edit go ahead only under a lease still held.
func grantedNow(state string) bool { return state == store.LeaseGranted }

// grantedInRun covers a pushed file under a lease still held or released
// since: a builder edits under its lease and then releases it, as its brief
// asks, and the push comes after. A released lease was granted first, since
// only a granted lease is ever released.
//
// It also counts a lease released by idle expiry or by the run being
// interrupted, not only one the builder gave back. That is a choice: the
// store records all three the same way, and each lease was granted while the
// edits under it were made, so the push of those edits is still covered.
func grantedInRun(state string) bool {
	return state == store.LeaseGranted || state == store.LeaseReleased
}

// firstUnleased returns the first surface covering rel that ticket holds no
// lease on, as the run shows it, and the leases of ticket's covering it.
func (v repoSurfaces) firstUnleased(ticket, rel string, covers func(string) bool) (string, []int64) {
	var held []int64
	for _, sf := range v.surfaces {
		if !InSurface(sf, rel) || v.free[store.SurfaceRef(sf.Repo, sf.Name)] {
			continue
		}
		i := slices.IndexFunc(v.leases, func(l store.Lease) bool {
			return l.Repo == sf.Repo && l.Surface == sf.Name && l.TicketKey == ticket && ticket != "" && covers(l.State)
		})
		if i < 0 {
			return store.ShowSurface(v.multi, sf.Repo, sf.Name), nil
		}
		held = append(held, v.leases[i].ID)
	}
	return "", held
}

// Violation is a changed file inside a surface its ticket holds no lease on.
type Violation struct {
	Path    string
	Surface string
}

// UnleasedFiles returns the files, as slash-separated paths relative to the
// repo root, that lie inside a surface ticket was granted no lease on in the
// run, whether that lease is still held or released since. The files are the
// ticket's repo's, so only that repo's surfaces count. The conductor runs it
// on a branch's changed files before a push, which catches what the edit
// hook cannot see: files a shell command wrote.
func UnleasedFiles(ctx context.Context, st *store.Store, runID int64, ticket string, files []string) ([]Violation, error) {
	v, err := ticketSurfaces(ctx, st, runID, ticket)
	if err != nil {
		return nil, err
	}
	var out []Violation
	for _, f := range files {
		surface, _ := v.firstUnleased(ticket, f, grantedInRun)
		if surface != "" {
			out = append(out, Violation{Path: f, Surface: surface})
		}
	}
	return out, nil
}
