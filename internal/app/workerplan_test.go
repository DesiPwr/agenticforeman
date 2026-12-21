package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DesiPwr/agenticforeman/internal/claudecli"
)

func TestAWorkersFirstSampleCarriesItsFirstPlanReading(t *testing.T) {
	t.Parallel()
	s := newWorkerSource(func(context.Context) (claudecli.Probe, error) {
		time.Sleep(50 * time.Millisecond)
		return claudecli.Probe{Known: true, Weekly: 0.6, At: time.Now()}, nil
	})
	got, err := s.Sample(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Plan == nil || got.Plan.Weekly != 0.6 || got.Plan.Current != 0.6 || got.Plan.Reading {
		t.Fatalf("plan %+v; want the first read's 60%%", got.Plan)
	}
	if s.StackPeak(context.Background()) != 0 {
		t.Error("a worker that builds nothing yet measured a stack")
	}
}

func TestAWorkersFailedPlanReadSaysWhyAndStillReports(t *testing.T) {
	t.Parallel()
	s := newWorkerSource(func(context.Context) (claudecli.Probe, error) {
		return claudecli.Probe{}, errors.New("claude -p /usage: not logged in")
	})
	got, err := s.Sample(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Plan == nil || got.Plan.Failed == "" || got.Plan.Current != 0 {
		t.Fatalf("plan %+v; want no figure and why the read failed", got.Plan)
	}
}
