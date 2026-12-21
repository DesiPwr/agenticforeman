package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/api"
)

const billingPRD = "# Billing\n\nVersion: 1.3\n\n### 4.2.1 Totals\n\nThe total is the sum of lines.\n**Scope:** All tenants.\n"

func intakeBackend(t *testing.T) *backend {
	t.Helper()
	st := seededStore(t, filepath.Join(t.TempDir(), "afm.db"))
	return newBackend(st, backendConfig{})
}

func TestBackendIntakeKeepsClausesWithTheirIDs(t *testing.T) {
	t.Parallel()
	b := intakeBackend(t)
	ctx := context.Background()
	d, err := b.Intake(ctx, api.IntakeRequest{Name: "prd-billing", Epic: "DEV-10", Format: "markdown", Text: billingPRD, By: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if d.ID == 0 || d.Version != "1.3" || d.Clauses != 2 || d.By != "ann" || d.Epic != "DEV-10" || d.Created.IsZero() {
		t.Errorf("Intake = %+v", d)
	}
	cs, err := b.IntakeClauses(ctx, d.ID)
	if err != nil || len(cs) != 2 {
		t.Fatalf("IntakeClauses = %+v, %v", cs, err)
	}
	if cs[0].ID != "prd-billing@v1.3#4.2.1.s1" || cs[1].ID != "prd-billing@v1.3#4.2.1.s2" || cs[1].Label != "Scope" || cs[1].Text != "All tenants." {
		t.Errorf("clauses = %+v", cs)
	}
	docs, err := b.IntakeDocs(ctx)
	if err != nil || len(docs) != 1 || docs[0] != d {
		t.Errorf("IntakeDocs = %+v, %v; want [%+v]", docs, err, d)
	}
}

func TestBackendIntakeRefusesTheSameVersionTwice(t *testing.T) {
	t.Parallel()
	b := intakeBackend(t)
	ctx := context.Background()
	r := api.IntakeRequest{Name: "prd-billing", Epic: "DEV-10", Format: "markdown", Text: billingPRD}
	if _, err := b.Intake(ctx, r); err != nil {
		t.Fatal(err)
	}
	// The same version given by flag, with a v, is the same version.
	r.Version = "v1.3"
	_, err := b.Intake(ctx, r)
	if !errors.Is(err, api.ErrConflict) || !strings.Contains(err.Error(), "prd-billing v1.3 is already taken in as intake 1") {
		t.Fatalf("second v1.3: %v; want a conflict that says so", err)
	}
}

func TestBackendIntakeVersionAndFormat(t *testing.T) {
	t.Parallel()
	noVersion := "### 1 A\n\nOne.\n"
	tests := []struct {
		name    string
		r       api.IntakeRequest
		version string
		err     error
	}{
		{name: "given when the document has none", r: api.IntakeRequest{Text: noVersion, Version: "2.0"}, version: "2.0"},
		{name: "given and agreeing", r: api.IntakeRequest{Text: billingPRD, Version: "1.3"}, version: "1.3"},
		{name: "given and disagreeing", r: api.IntakeRequest{Text: billingPRD, Version: "1.4"}, err: api.ErrInvalid},
		{name: "none at all", r: api.IntakeRequest{Text: noVersion}, err: api.ErrInvalid},
		{name: "a format not shipped", r: api.IntakeRequest{Text: billingPRD, Format: "docx"}, err: api.ErrInvalid},
		{name: "an unknown format", r: api.IntakeRequest{Text: billingPRD, Format: "rtf"}, err: api.ErrInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := tt.r
			r.Name, r.Epic = "doc", "DEV-1"
			if r.Format == "" {
				r.Format = "markdown"
			}
			d, err := intakeBackend(t).Intake(context.Background(), r)
			if tt.err != nil {
				if !errors.Is(err, tt.err) {
					t.Errorf("err = %v, want %v", err, tt.err)
				}
				return
			}
			if err != nil || d.Version != tt.version {
				t.Errorf("Intake = %+v, %v; want version %s", d, err, tt.version)
			}
		})
	}
}

func TestBackendIntakeClausesOfAnUnknownDocument(t *testing.T) {
	t.Parallel()
	if _, err := intakeBackend(t).IntakeClauses(context.Background(), 7); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}
