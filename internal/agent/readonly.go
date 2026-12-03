package agent

import "context"

type readOnlyToolsKey struct{}

// WithReadOnlyTools makes reviewed action-level read authority mandatory for
// unattended runs. Prompt text and a tool-level allowlist cannot grant writes.
func WithReadOnlyTools(ctx context.Context) context.Context {
	return context.WithValue(ctx, readOnlyToolsKey{}, true)
}

func readOnlyTools(ctx context.Context) bool {
	enabled, ok := ctx.Value(readOnlyToolsKey{}).(bool)
	return ok && enabled
}
