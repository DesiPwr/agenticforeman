package e2eseed

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

func TestSeedMachineKeepsAnApprovedMachineWithItsKey(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "afm.db")
	if err := SeedMachine(ctx, path, "ann-mbp=SHA256:abc"); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.MachineByName(ctx, "ann-mbp")
	_ = st.Close()
	if err != nil {
		t.Fatal(err)
	}
	if m.State != store.MachineApproved || m.Fingerprint != "SHA256:abc" {
		t.Errorf("machine %+v", m)
	}
	for _, bad := range []string{"", "ann-mbp", "=fp", "ann-mbp=", "ann-mbp=SHA256:abc"} {
		if err := SeedMachine(ctx, path, bad); err == nil {
			t.Errorf("%q seeded", bad)
		}
	}
}
