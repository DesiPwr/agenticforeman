package app

import (
	"context"

	"github.com/DesiPwr/agenticforeman/internal/store"
)

// onWorker is the conductor's check runner's Skip: a ticket a worker
// machine holds the live lease of has its worktree, and its own check
// runner, on that worker.
func onWorker(st *store.Store) func(ctx context.Context, key string) bool {
	return func(ctx context.Context, key string) bool {
		_, err := st.LiveMachineLease(ctx, key)
		return err == nil
	}
}
