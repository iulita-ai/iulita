package telegram

import (
	"context"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

// SendMessageDiagnostic sends chunks once and reports only observed Telegram acknowledgements.
func (c *Channel) SendMessageDiagnostic(ctx context.Context, conversation, text string) (diagnostics.Result, error) {
	r := diagnostics.DefaultResult(nil)
	r.DispatchScope = "channel_message"
	target, err := c.resolveTarget(ctx, conversation)
	if err != nil {
		r.Outcome, r.DispatchState, r.EffectKind, r.EffectState = diagnostics.OutcomeBlocked, diagnostics.NotDispatched, diagnostics.EffectNone, diagnostics.EffectStateNone
		r.Cause = &diagnostics.Cause{Category: diagnostics.CategoryPolicy, Code: "access_unavailable"}
		return r, err
	}
	chunks := telegramHTMLChunks(text)
	acknowledged := 0
	for _, chunk := range chunks {
		if err = ctx.Err(); err != nil {
			break
		}
		r.DispatchState, r.EffectKind, r.EffectState = diagnostics.Dispatched, diagnostics.EffectRemoteWrite, diagnostics.EffectStateUnknown
		var messageID int
		messageID, err = c.sendHTMLContext(ctx, target.ChatID, chunk, 0, nil, effectParty, target.ThreadID)
		if err != nil || messageID <= 0 {
			break
		}
		acknowledged++
	}
	if err != nil || acknowledged != len(chunks) || acknowledged == 0 {
		r.Outcome = diagnostics.OutcomeUnknown
		if acknowledged > 0 {
			r.Outcome, r.EffectState = diagnostics.OutcomePartial, diagnostics.EffectPartial
		}
		r.Cause = &diagnostics.Cause{Category: diagnostics.CategoryUnknown, Code: "delivery_unconfirmed"}
		return r, err
	}
	r.Outcome, r.EffectState = diagnostics.OutcomeSucceeded, diagnostics.EffectConfirmed
	r.Verification, r.VerificationScope = diagnostics.VerificationVerified, diagnostics.VerifyProviderAck
	r.VerifierRef, r.CheckedAt = "telegram-message-ack-v1", time.Now().UTC()
	return r, nil
}
