package mcpclient

import "context"

// ReadProjectionCheck binds an already projected response to the original
// owner, conversation, reviewed capability and connection revision. No data,
// arguments or credentials are loaded or retained by this check.
func (s *Service) ReadProjectionCheck(sc Scope, p Plan) func(context.Context) error {
	id, hash, revision, generation := p.ID, p.Hash, p.ConnectionRevision, p.Generation
	descriptor := p.Call.DescriptorRevision
	return func(ctx context.Context) error {
		current, ok := ScopeFrom(ctx)
		if !ok || current != sc || sc.CallerID != "main" || s.admit(ctx, sc) != nil {
			return ErrDenied
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		x := s.executions[id]
		if !s.policy.Enabled || x == nil || x.Owner != sc.OwnerID || x.PlanHash != hash ||
			x.State != "succeeded" || x.SideEffectState != "provider_reported_complete" {
			return ErrDenied
		}
		c, err := s.getLocked(sc, x.ConnectionID)
		if err != nil || c.Generation != generation || c.Revision != revision || c.Desired != "enabled" ||
			c.ResultMode != "model" || c.Transport == "stdio" && !s.stdioEnabled ||
			c.Transport == "http" && !s.originAllowedLocked(c.Endpoint) {
			return ErrDenied
		}
		for i := range c.Items {
			item := &c.Items[i]
			if item.ID == x.ItemID && item.Revision == descriptor && item.Kind == "tool" && item.Allowed &&
				item.Effect == "read" && item.ErrorCode == "" {
				return nil
			}
		}
		return ErrDenied
	}
}
