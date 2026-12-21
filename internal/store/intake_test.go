package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestIntakeKeepsADocumentsClausesInOrder(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	clauses := []IntakeClause{
		{ID: "prd-billing@v1.3#4.2.1.s1", Requirement: "4.2.1", Sentence: 1, Text: "Totals add up."},
		{ID: "prd-billing@v1.3#4.2.1.s2", Requirement: "4.2.1", Sentence: 2, Label: "Scope", Text: "All tenants."},
		{ID: "prd-billing@v1.3#1.s1", Requirement: "1", Sentence: 1, Text: "Later in the file, lower in number."},
	}
	d, err := s.CreateIntake(ctx, IntakeDoc{Name: "prd-billing", Version: "1.3", Epic: "DEV-10", Format: "markdown", Text: "# doc", By: "ann"}, clauses)
	if err != nil {
		t.Fatal(err)
	}
	if d.ID == 0 || d.Clauses != 3 || d.CreatedAt.IsZero() {
		t.Errorf("created %+v", d)
	}
	got, err := s.IntakeClauses(ctx, d.ID)
	if err != nil || !slices.Equal(got, clauses) {
		t.Errorf("IntakeClauses = %+v, %v; want them in document order", got, err)
	}
	read, err := s.GetIntake(ctx, d.ID)
	if err != nil || read != d {
		t.Errorf("GetIntake = %+v, %v; want %+v", read, err, d)
	}
}

func TestIntakeRefusesTheSameVersionTwice(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	first, err := s.CreateIntake(ctx, IntakeDoc{Name: "roles", Version: "1.1", Epic: "DEV-1", Format: "markdown"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CreateIntake(ctx, IntakeDoc{Name: "roles", Version: "1.1", Epic: "DEV-2", Format: "markdown"},
		[]IntakeClause{{ID: "roles@v1.1#1.s1", Requirement: "1", Sentence: 1, Text: "x"}})
	if !errors.Is(err, ErrExists) || !strings.Contains(err.Error(), "intake 1") {
		t.Fatalf("second roles v1.1: %v; want ErrExists naming intake %d", err, first.ID)
	}
	if _, err := s.CreateIntake(ctx, IntakeDoc{Name: "roles", Version: "1.2", Epic: "DEV-1", Format: "markdown"}, nil); err != nil {
		t.Errorf("a new version was refused: %v", err)
	}
	docs, err := s.ListIntakes(ctx)
	if err != nil || len(docs) != 2 || docs[0].Version != "1.2" {
		t.Errorf("ListIntakes = %+v, %v; want two, newest first", docs, err)
	}
}

func TestIntakeMissIsNotFound(t *testing.T) {
	t.Parallel()
	s, _ := openTest(t)
	ctx := context.Background()
	if _, err := s.IntakeClauses(ctx, 9); !errors.Is(err, ErrNotFound) {
		t.Errorf("IntakeClauses(9) = %v, want ErrNotFound", err)
	}
	if _, err := s.GetIntake(ctx, 9); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetIntake(9) = %v, want ErrNotFound", err)
	}
	d, err := s.CreateIntake(ctx, IntakeDoc{Name: "empty", Version: "1", Epic: "DEV-1", Format: "markdown"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.IntakeClauses(ctx, d.ID); err != nil || len(got) != 0 {
		t.Errorf("a document with no clauses: %v, %v", got, err)
	}
}
