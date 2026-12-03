package channel

import (
	"context"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

// DiagnosticMessageSender can prove only the delivery guarantees of its own
// transport. A legacy MessageSender's nil error is not delivery evidence.
type DiagnosticMessageSender interface {
	SendMessageDiagnostic(context.Context, string, string) (diagnostics.Result, error)
}

// SendMessageDiagnostic uses native transport proof when available; legacy nil errors stay unverified.
func SendMessageDiagnostic(ctx context.Context, sender MessageSender, conversation, text string) (diagnostics.Result, error) {
	if native, ok := sender.(DiagnosticMessageSender); ok {
		return native.SendMessageDiagnostic(ctx, conversation, text)
	}
	err := sender.SendMessage(ctx, conversation, text)
	r := diagnostics.DefaultResult(err)
	if err != nil {
		r.Cause = &diagnostics.Cause{Category: diagnostics.CategoryUnknown, Code: "delivery_unconfirmed"}
	}
	return r, err
}
