package scheduler

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/review"
	"github.com/DesiPwr/agenticforeman/internal/sandbox"
	"github.com/DesiPwr/agenticforeman/internal/store"
	"github.com/DesiPwr/agenticforeman/internal/tracker"
)

// baseSurface is a surface a consumer builds against as it is on the base
// branch, since its producers merged without a frozen contract. Dropped
// are its producers dropped from the run, which will never write it.
type baseSurface struct {
	Name      string
	Producers []string
	Dropped   []string
}

// builderBrief is a builder's role. contracts are the surfaces its ticket
// produces that other tickets build against: their consumers wait until the
// architect freezes a contract, so writing it comes first. onBase are the
// surfaces it consumes with no contract, whose producers merged. commit is
// the repo's commit subject shape, if the pack sets one.
func builderBrief(sb sandbox.Sandbox, commit string, contracts []store.Surface, onBase []baseSurface) string {
	return fmt.Sprintf(`You are the builder for one ticket, working in this git worktree on branch %s.

- Build the ticket test-first: write a test, see it fail, then make it pass.
- Follow the repo's CLAUDE.md.
`+review.ToolingRule+`
- Run the run's checks, and any long test run, with the hub's run_check tool, not in your own shell: afm runs it
  outside your session and gives you the result when it finishes, however long it takes.
  A check you could not see finish is not a reason to report blocked: commit and report done, as afm runs every
  check before QA.
- Commit your work on this branch with clear commit messages.%s
- Never push, rebase or force push. afm pushes and opens the pull request.
%s%s%s
When you finish, end your reply with exactly this block, and nothing after it:

`+"```afm-report"+`
{"status": "done", "summary": "what you built and how you checked it"}
`+"```"+`

If you cannot finish, use "blocked" as the status and say why in the summary.`, sb.Branch, commitBrief(commit, sb.Key),
		stackBrief(sb), contractsBrief(contracts), onBaseBrief(onBase))
}

// WorkerBrief is the builder's role for ticket key built on a worker
// machine on branch, with the repo's commit shape: the
// conductor's own brief, less the stack and contracts, which the worker's
// grant does not carry.
func WorkerBrief(key, branch, commitShape string) string {
	return builderBrief(sandbox.Sandbox{Key: key, Branch: branch}, commitShape, nil, nil)
}

// commitBrief states the repo's commit subject shape, since its checks
// refuse a commit in any other.
func commitBrief(shape, key string) string {
	if shape == "" {
		return ""
	}
	return fmt.Sprintf("\n- Commit subjects in this repo are shaped `%s`: KEY is %s, type and scope as the repo's\n  conventional commits use them.", shape, key)
}

// onBaseBrief tells a consumer which surfaces have no contract to build
// against, so it reads the merged code instead.
func onBaseBrief(onBase []baseSurface) string {
	if len(onBase) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`
Your ticket consumes surfaces with no frozen contract: the tickets that produce them merged their pull requests
without one. Build against each as it is on the base branch, which your worktree starts from: read the code there.
`)
	for _, sf := range onBase {
		var by []string
		if len(sf.Producers) > 0 {
			by = append(by, "produced by "+strings.Join(sf.Producers, ", ")+", merged")
		}
		if len(sf.Dropped) > 0 {
			by = append(by, strings.Join(sf.Dropped, ", ")+" dropped from the run, so will never write it")
		}
		fmt.Fprintf(&b, "- %s: %s\n", sf.Name, strings.Join(by, "; "))
	}
	return b.String()
}

// frozenElsewhereBrief gives a consumer the frozen text of each contract it
// builds against from another repo of the run: that contract's file is in
// its producer's repo, not this worktree, and the producer may not have
// merged yet.
func frozenElsewhereBrief(frozen []store.ContractVersion) string {
	if len(frozen) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`
Your ticket builds against contracts owned by another repo of this run, frozen by the architect. Their files
are in that repo, not your worktree, and their code may not be merged yet: build to the text below. If one
changes, afm pauses you with the difference.
`)
	for _, cv := range frozen {
		fmt.Fprintf(&b, "\n--- %s v%d (frozen) ---\n%s", store.SurfaceRef(cv.Repo, cv.Surface), cv.Version, cv.Body)
		if !strings.HasSuffix(cv.Body, "\n") {
			b.WriteString("\n")
		}
	}
	return b.String()
}

// StackBrief is what the builder of a ticket on a worker machine is told
// of the stack the machine brought up for it, as stackBrief
// tells the conductor's: "" for a ticket with none.
func StackBrief(sb sandbox.Sandbox) string { return stackBrief(sb) }

// stackBrief tells the builder where its own copy of the stack listens, since
// every port is chosen afresh for each ticket.
func stackBrief(sb sandbox.Sandbox) string {
	if sb.InStack {
		return fmt.Sprintf(`
Your stack runs as the Docker Compose project %s, built from this branch, with every service in one
network namespace: inside it, each service answers on localhost at its own port, as the tests expect.
Nothing is published on this machine, so the stack is not reachable from this worktree. The run's
in-stack checks run there. To try one test there, call the hub's stack_test tool with the test name and
package: afm runs it in the stack and gives you its output and exit status. Never run docker yourself.
`, sb.Project)
	}
	if len(sb.Services) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, `
Your stack runs as the Docker Compose project %s, with its own database. There are no fixed host ports:
use these, and pass -p %s to any docker compose command.
`, sb.Project, sb.Project)
	for _, ep := range sb.Services {
		fmt.Fprintf(&b, "- %s port %d: %s\n", ep.Service, ep.Port, ep.Host)
	}
	return b.String()
}

// sandboxEnv points the gate's checks at the ticket's own stack: a check that
// runs docker compose then works on this ticket's project, not the repo's
// default one.
func sandboxEnv(sb sandbox.Sandbox) []string {
	if sb.Project == "" {
		return nil
	}
	return []string{"COMPOSE_PROJECT_NAME=" + sb.Project}
}

// noContractFile stands for a surface's contract file in a repo whose own
// conventions keep no contracts: afm's store holds the contract instead, so
// afm's own docs/contracts layout never leaks into a team's repo.
const noContractFile = "no contract file, as the repo keeps none: propose the text and afm keeps it; " +
	"add no contract file unless the ticket's criteria ask for one"

func contractsBrief(contracts []store.Surface) string {
	if len(contracts) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`
Your ticket produces surfaces other tickets build against, and they wait for its contract. Before you change
one of them, write its contract (types, functions or endpoints, schema, error cases) to the surface's contract
file, where it has one, then propose it with the hub's contract_propose tool, giving the surface and the file's whole text. The
architect freezes it or refuses it with a reason, which reaches you as a message; if refused, fix and propose again.
`)
	for _, sf := range contracts {
		fmt.Fprintf(&b, "- %s (%s): %s\n", sf.Name, strings.Join(sf.Paths, ", "), cmp.Or(sf.Contract, noContractFile))
	}
	return b.String()
}

func builderPrompt(t tracker.Ticket) string {
	return fmt.Sprintf("Ticket %s: %s\n%s\n\n%s", t.Key, t.Title, t.URL, t.Description)
}
