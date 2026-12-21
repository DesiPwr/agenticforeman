package e2eseed

import (
	"context"
	"fmt"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// SeedMachine keeps an approved worker machine, given as name=fingerprint
// of its link key, through the store's machine record alone, as
// approving its join request will once DEV-403 lets a person do so, so the
// e2e suite's worker can connect.
func SeedMachine(ctx context.Context, path, spec string) error {
	name, fingerprint, ok := strings.Cut(spec, "=")
	if !ok || name == "" || fingerprint == "" {
		return fmt.Errorf("seed a machine: want name=fingerprint, got %q", spec)
	}
	st, err := store.Open(ctx, path)
	if err != nil {
		return fmt.Errorf("seed machine %s: %w", name, err)
	}
	defer func() { _ = st.Close() }()
	_, err = st.CreateMachine(ctx, store.Machine{
		Name: name, Owner: "e2e", Fingerprint: fingerprint, State: store.MachineApproved, SlotsOffered: 1, SlotsAllowed: 1,
	})
	if err != nil {
		return fmt.Errorf("seed machine %s: %w", name, err)
	}
	return nil
}
