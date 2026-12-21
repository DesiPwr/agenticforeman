package app

import (
	"context"
	"errors"

	"github.com/DesiPwr/agenticforeman/internal/api"
	"github.com/DesiPwr/agenticforeman/internal/release"
	"github.com/DesiPwr/agenticforeman/internal/store"
)

// takeRelease records that the server runs version from now. A build that
// is not a release records nothing: a proven server never takes one.
func takeRelease(ctx context.Context, st *store.Store, version string) error {
	if !release.IsRelease(version) {
		return nil
	}
	return st.TakeRelease(ctx, version) //nolint:wrapcheck // store errors name the release
}

// releaseTrial reads, for GET /server, how the server's release has done
// since it took it; nil when it has recorded none.
func releaseTrial(st *store.Store) func(ctx context.Context) (*api.ReleaseTrial, error) {
	return func(ctx context.Context) (*api.ReleaseTrial, error) {
		tr, err := st.ReleaseTrial(ctx)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err //nolint:wrapcheck // store errors say what failed
		}
		return &api.ReleaseTrial{Since: tr.Since, Finished: tr.Finished, Failed: tr.Failed}, nil
	}
}
