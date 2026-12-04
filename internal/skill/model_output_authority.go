package skill

import (
	"context"
	"sync"
)

type modelOutputAuthorityKey struct{}
type modelOutputAuthorityCapture struct {
	mu     sync.Mutex
	checks []func(context.Context) error
}

func withModelOutputAuthorityCapture(ctx context.Context) context.Context {
	return context.WithValue(ctx, modelOutputAuthorityKey{}, &modelOutputAuthorityCapture{})
}

// RegisterModelOutputAuthority retains only native checks in this invocation.
// It grants no access and never serializes a credential or callback to a model.
func RegisterModelOutputAuthority(ctx context.Context, check func(context.Context) error) {
	capture, ok := ctx.Value(modelOutputAuthorityKey{}).(*modelOutputAuthorityCapture)
	if !ok || capture == nil || check == nil {
		return
	}
	capture.mu.Lock()
	capture.checks = append(capture.checks, check)
	capture.mu.Unlock()
}

func capturedModelOutputAuthority(ctx context.Context) func(context.Context) error {
	capture, ok := ctx.Value(modelOutputAuthorityKey{}).(*modelOutputAuthorityCapture)
	if !ok || capture == nil {
		return nil
	}
	capture.mu.Lock()
	checks := append([]func(context.Context) error(nil), capture.checks...)
	capture.mu.Unlock()
	if len(checks) == 0 {
		return nil
	}
	return func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, check := range checks {
			if err := check(ctx); err != nil {
				return err
			}
		}
		return ctx.Err()
	}
}
