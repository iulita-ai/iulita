package diagnostics

import "context"

// CheckScope revalidates the captured generation without rebinding it to a new
// one. Delivery/read APIs call it after rendering, immediately before release.
func (s *Service) CheckScope(ctx context.Context, scope Scope) error {
	if !s.ExplainEnabled() || !scope.Valid() || scope.Generation == 0 || s.repo == nil || ctx.Err() != nil {
		return ErrStaleScope
	}
	generation, err := s.repo.Epoch(ctx, scope)
	if err != nil || generation != scope.Generation {
		return ErrStaleScope
	}
	return nil
}
