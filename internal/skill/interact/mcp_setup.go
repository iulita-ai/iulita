package interact

import "context"

// MCPSetupSender attaches a native dashboard button to the current reply.
// The transport owns its destination. An empty connection ID opens the picker.
type MCPSetupSender func(ctx context.Context, owner, connectionID string) error

type mcpSetupKey struct{}

// WithMCPSetupSender scopes the presentation to one authenticated message.
func WithMCPSetupSender(ctx context.Context, send MCPSetupSender) context.Context {
	return context.WithValue(ctx, mcpSetupKey{}, send)
}

// MCPSetupSenderFrom returns the transport-installed presenter, if available.
func MCPSetupSenderFrom(ctx context.Context) (MCPSetupSender, bool) {
	send, ok := ctx.Value(mcpSetupKey{}).(MCPSetupSender)
	return send, ok && send != nil && ctx.Err() == nil
}
