package app

import (
	"context"
	"fmt"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// UsageLimit is the server's plan usage limit.
func (b *backend) UsageLimit(ctx context.Context) (api.UsageLimit, error) {
	v, err := b.st.UsageLimit(ctx)
	if err != nil {
		return api.UsageLimit{}, err //nolint:wrapcheck // store errors say what failed
	}
	return api.UsageLimit{Limit: v, Default: store.DefaultUsageLimit}, nil
}

// SetUsageLimit keeps the plan usage limit; placement and running runs read
// it from their next placement and tick on.
func (b *backend) SetUsageLimit(ctx context.Context, limit float64, by string) (api.UsageLimit, error) {
	if limit <= 0 || limit > 1 {
		return api.UsageLimit{}, fmt.Errorf("%w: the plan usage limit is above 0 and at most 1, not %v", api.ErrInvalid, limit)
	}
	if err := b.st.SetUsageLimit(ctx, limit); err != nil {
		return api.UsageLimit{}, err //nolint:wrapcheck // store errors say what failed
	}
	b.cfg.Log.Info("plan usage limit set", "limit", limit, "by", by)
	return b.UsageLimit(ctx)
}
