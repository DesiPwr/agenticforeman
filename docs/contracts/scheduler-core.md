# Contract: scheduler.core

Package `internal/scheduler`: the conductor loop for one run. Files: scheduler.go, build.go,
brief.go, broker.go, status.go, capacity.go, stall.go.

This version changes only the types the scheduler runs builders with and the errors
it acts on: both now come from `internal/runtime`, and the package no longer imports
`internal/claudecli`. Everything else (Tracker, Sandboxes, Gate, Shipper, Store, Surfaces,
Architect, Plan, Capacity, Deps, Config, New, Run, the ticket states, the builder brief) is
unchanged.

## Capacity (unchanged)

```go
// Capacity says whether the machine has room for one more agent and its
// sandbox. live is the sandboxes running now, starting how many of them
// started since the last poll tick. *capacity.Gate is one.
type Capacity interface {
	Check(ctx context.Context, live, starting int) capacity.Verdict
}

const (
	EventCapacityWaiting = "capacity_waiting" // a check failed; the ticket waits for the next tick
	EventCapacityCleared = "capacity_cleared" // a ticket that waited has started
	EventCapacityStopped = "capacity_stopped" // the weekly cap stopped the run
)
var CapacityEventKinds = []string{EventCapacityWaiting, EventCapacityCleared, EventCapacityStopped}

const (CapacityWaiting = "waiting"; CapacityCleared = "cleared"; CapacityStopped = "stopped")

// CapacityState reads a ticket's capacity events, oldest first, and returns
// where it stands and, while it waits or after a stop, why.
func CapacityState(evs []store.Event) (state, why string)

var ErrWeeklyCap = errors.New("weekly plan usage over its cap")
```

`Deps.Capacity` is optional. When set, the scheduler calls `Check` before each ticket's builder
takes turns (a fresh build, a stall retry, or a base-branch update of an open pull request),
with the sandboxes running now and the number started since the last poll tick. A verdict that
is not OK and not Stop leaves the ticket for the next tick and writes `capacity_waiting` once per
new reason; a later OK writes `capacity_cleared`. A Stop verdict writes `capacity_stopped`, starts nothing more and ends the run
with `ErrWeeklyCap` once running builds finish. A capacity probe plugs in behind this interface
with no scheduler change.

## Builder

```go
// Builder runs builder agents. Any runtime.Runtime is one, as is *runtime.Driver.
type Builder interface {
	Start(ctx context.Context, req runtime.Request) (runtime.Result, error)
	Resume(ctx context.Context, req runtime.Request) (runtime.Result, error)
}
```

`claudecli.Request` and `claudecli.Result` were already aliases of these types, so every
existing Builder (`*claudecli.Runner`, `*claudecli.Adapter`, `*runtime.Driver`) still satisfies
it without change. The builder's report is `runtime.Report`, parsed with
`runtime.ParseReport(text) *runtime.Report` (moved from `claudecli.ParseReport`, which stays
as a wrapper calling it).

## Errors the scheduler acts on

Defined in `internal/runtime`; `claudecli.ErrAuth`, `claudecli.ErrTimeCap` and
`claudecli.ErrUsageCap` are the same values (`claudecli.ErrAuth = runtime.ErrAuth`), so
`errors.Is` matches either name.

| Error | Meaning | What the scheduler does (unchanged) |
| --- | --- | --- |
| `runtime.ErrAuth` | the runtime is not logged in, or lost its login | interrupts the ticket and stops the run |
| `runtime.ErrUsageCap` | plan usage is over the threshold, or the plan refused the turn | never stops the run: the ticket, its work kept, waits on plan usage (queued, `waits on plan usage: ...` with the figure) and its refused turn goes on by itself once the capacity checks find usage under the run's limit; a base update's refused review runs again on its kept merge. It uses no retry and is not held for a person |
| `runtime.ErrTimeCap` | a turn ran past its time cap; its session can be resumed | resumes the builder once with the time-cap prompt |
| `runtime.ErrBlockingUnhandled` | as before | stalls the ticket, no resume |

No other error is new.
