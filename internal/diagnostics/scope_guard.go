package diagnostics

import "context"

type authorityKey struct{}

// WithAuthority binds an immutable ingress identity check to an operation.
// Existing checks are composed; derived native contexts must retain this value.
func WithAuthority(ctx context.Context, check func(context.Context) error) context.Context {
	previous, ok := ctx.Value(authorityKey{}).(func(context.Context) error)
	if !ok {
		previous = nil
	}
	return context.WithValue(ctx, authorityKey{}, func(current context.Context) error {
		if previous != nil {
			if err := previous(current); err != nil {
				return err
			}
		}
		if check == nil {
			return ErrAuthorization
		}
		return check(current)
	})
}

// CheckAuthority rechecks the captured authenticated principal without rebinding.
func CheckAuthority(ctx context.Context) error {
	if check, ok := ctx.Value(authorityKey{}).(func(context.Context) error); ok {
		return check(ctx)
	}
	return ctx.Err()
}

// CheckScope revalidates the captured generation without rebinding it to a new
// one. Delivery/read APIs call it after rendering, immediately before release.
func (s *Service) CheckScope(ctx context.Context, scope Scope) error {
	if !s.ExplainEnabled() {
		return ErrStaleScope
	}
	return s.ValidateScope(ctx, scope)
}

// ValidateScope checks current lifecycle authority without requiring the
// explanation feature. Observation and native delivery use the same fence.
func (s *Service) ValidateScope(ctx context.Context, scope Scope) error {
	if s == nil || s.closed.Load() || !scope.Valid() || scope.Generation == 0 || s.repo == nil || ctx.Err() != nil {
		return ErrStaleScope
	}
	if CheckAuthority(ctx) != nil {
		return ErrStaleScope
	}
	generation, err := s.repo.Epoch(ctx, scope)
	if err != nil || generation != scope.Generation {
		return ErrStaleScope
	}
	return nil
}
