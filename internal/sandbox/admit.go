package sandbox

import (
	"context"
	"fmt"
)

// Admitter holds an in-stack check until the conductor's check queue
// admits it on the machine it runs on, and gives what ends it, told the
// check's run with what it measured.
type Admitter interface {
	AdmitCheck(ctx context.Context, key, name string) (func(ctx context.Context, rc CheckRun), error)
}

// Admit waits for a to admit key's check name, a nil a admitting it at
// once. The func it gives ends the check.
func Admit(ctx context.Context, a Admitter, key, name string) (func(context.Context, CheckRun), error) {
	if a == nil {
		return func(context.Context, CheckRun) {}, nil
	}
	done, err := a.AdmitCheck(ctx, key, name)
	if err != nil {
		return nil, fmt.Errorf("wait for room to run %s: %w", name, err)
	}
	return done, nil
}
