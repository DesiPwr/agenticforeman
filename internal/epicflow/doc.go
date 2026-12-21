// Package epicflow holds the whole-epic flow test (make test-epic): the real
// afm server, its API, store and scheduler, on real SQLite and real git
// repos, drives a two-repo epic from a requirements document to merged pull
// requests. Only the outside services are faked: Claude, GitHub and the
// tracker. The test builds only with the epic tag, so it has no code of its
// own outside the test files.
//
// # Seen failing before the fixes
//
// Each fix the flow guards was undone in the working tree,
// go test -tags epic -run TestAnEpic ./internal/epicflow/ was run, and the
// fix was restored. Each run failed on its fault:
//
//   - OrderToLink in internal/plan/orderlinks.go walked
//     p.MergesAfter(key) again, which links contract waits, in place of
//     p.WaitsFor(key). The flow failed: "T-7 (Order list page) is blocked in
//     the tracker by ["T-1"], want only []".
//   - contractsFrozen in internal/scheduler/unfrozen.go
//     left contract waits out of the wait graph (l.contractWaits[key] = nil),
//     so no loop through them was found or broken. The run stalled at "afm
//     is building no ticket now; 6 held; 6 merged" until the flow's time ran
//     out.
//   - context.WithoutCancel was removed from ApprovePlan
//     (internal/app/planview.go) and keepRunStart (internal/app/continue.go).
//     The flow failed: "the epic's run 1 is planned, not building: ... its
//     options could not be kept ... context canceled". With keepRunStart
//     also only logging the failure, as before the fix, it failed at the
//     continue: "POST /runs/1/continue: 409 ... did not keep its options, so
//     it cannot be continued".
//   - The merge order of a contract wait against a tracker
//     blocker: before its fix, 11 of the 12 tickets merged and the
//     flow timed out, T-8's merge refused with "T-9 produces
//     acme/api:api.invoices and has not merged" while T-9 waited for its
//     blocker T-8.
//
// The fixes were undone by hand, as git revert and git apply were not
// available to the builder. With every fix in place make test-epic passed
// in 41 to 42 seconds under -race, and three runs in a row (-count=3)
// passed.
package epicflow
