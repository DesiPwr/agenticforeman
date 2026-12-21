package api

import (
	"net/http"
	"testing"
	"time"
)

// A plan from the UI sends no time cap or usage limit; the architect's
// runner is built from what POST /plans hands the backend, so it must get
// afm plan's defaults.
func TestPlanLeavingOutTimeCapAndUsageMaxGetsThePlanDefaults(t *testing.T) {
	for _, body := range []string{
		`{"Mode":"make","Project":"Epic","Tickets":["DEV-1"]}`,
		`{"Mode":"make","ProjectName":"afm","Tickets":["DEV-1"],"Run":{"ProjectName":"afm"}}`,
	} {
		var got PlanOptions
		b := &capturingBackend{fakeBackend: &fakeBackend{}, plan: &got}
		if a := call(t, newTestServer(t, b), "POST", "/plans", body); a.code != http.StatusOK {
			t.Fatalf("POST /plans %s = %d %s", body, a.code, a.body)
		}
		if got.TimeCap != 20*time.Minute || got.UsageMax != 0.8 {
			t.Fatalf("POST /plans %s planned with time cap %s, usage max %v; want 20m0s and 0.8", body, got.TimeCap, got.UsageMax)
		}
	}
}

func TestPlanKeepsTheTimeCapAndUsageMaxItIsSent(t *testing.T) {
	var got PlanOptions
	b := &capturingBackend{fakeBackend: &fakeBackend{}, plan: &got}
	body := `{"Mode":"make","Project":"Epic","TimeCap":300000000000,"UsageMax":0.5}`
	if a := call(t, newTestServer(t, b), "POST", "/plans", body); a.code != http.StatusOK {
		t.Fatalf("POST /plans = %d %s", a.code, a.body)
	}
	if got.TimeCap != 5*time.Minute || got.UsageMax != 0.5 {
		t.Fatalf("planned with time cap %s, usage max %v; want the sent 5m0s and 0.5", got.TimeCap, got.UsageMax)
	}
}

func TestRunLeavingOutTimeCapAndUsageMaxGetsTheRunDefaults(t *testing.T) {
	var got RunOptions
	b := &capturingBackend{fakeBackend: &fakeBackend{}, start: &got}
	o := validRun()
	o.TimeCap, o.UsageMax = 0, 0
	if a := call(t, newTestServer(t, b), "POST", "/runs", runBody(t, o)); a.code != http.StatusOK {
		t.Fatalf("POST /runs = %d %s", a.code, a.body)
	}
	if got.TimeCap != 90*time.Minute || got.UsageMax != 0.8 {
		t.Fatalf("started with time cap %s, usage max %v; want 90m0s and 0.8", got.TimeCap, got.UsageMax)
	}
}
