package channel

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

// DiagnosticRequest is an isolated authenticated ingress and delivery lifecycle.
// It retains no text, documents, route labels or external recipient identifiers.
type DiagnosticRequest struct {
	service  *diagnostics.Service
	scope    diagnostics.Scope
	ctx      context.Context
	root     diagnostics.Observation
	finished sync.Once
}
type diagnosticRequestKey struct{}
type rejectedDelivery struct{ error }
type blockedDelivery struct{ error }

func (e blockedDelivery) Unwrap() error { return e.error }

func (e rejectedDelivery) Unwrap() error { return e.error }

// RejectedDelivery marks a transport-native, definitive refusal before effect.
// Callers must never infer this property from an arbitrary upstream error string.
func RejectedDelivery(err error) error {
	if err == nil {
		return nil
	}
	return rejectedDelivery{err}
}

// RequestDiagnostics returns the transport-installed lifecycle, if present.
func RequestDiagnostics(ctx context.Context) *DiagnosticRequest {
	r, ok := ctx.Value(diagnosticRequestKey{}).(*DiagnosticRequest)
	if !ok {
		if service := diagnostics.ServiceFrom(ctx); service != nil {
			if scope, valid := diagnostics.ScopeFrom(ctx); valid {
				return &DiagnosticRequest{service: service, scope: scope, ctx: ctx}
			}
		}
		return nil
	}
	return r
}

// DiagnosticDelivery applies an existing transport lifecycle to one actual send.
func DiagnosticDelivery(ctx context.Context, action string, send func(context.Context) (bool, error)) error {
	return RequestDiagnostics(ctx).Delivery(ctx, action, send)
}

// GuardDiagnosticDelivery rejects stale captured authority before publishing content.
func GuardDiagnosticDelivery(ctx context.Context) error { return RequestDiagnostics(ctx).Guard(ctx) }

// BeginDiagnosticRequest captures current authority before a handler or queue.
// Unproved routes contribute finite aggregate counters instead of private rows.
func BeginDiagnosticRequest(ctx context.Context, service *diagnostics.Service, msg IncomingMessage) (context.Context, *DiagnosticRequest) {
	if captured := msg.Diagnostics; captured != nil && captured.service == service && captured.scope.OwnerID == msg.ResolvedUserID && captured.scope.ConversationID == msg.ChatID {
		return captured.ctx, captured
	}
	if service == nil || !service.ObserveEnabled() {
		return ctx, nil
	}
	ctx = diagnostics.WithService(ctx, service)
	if captured := msg.Diagnostics; captured != nil && captured.scope.OwnerID == msg.ResolvedUserID {
		ctx = diagnostics.WithTrace(ctx, diagnostics.TraceFrom(captured.ctx))
	}
	private := msg.ProvenPrivateRoute || msg.ResolvedUserID != "" && msg.ChatID == "web:"+msg.ResolvedUserID || msg.ChannelType == "console"
	if !private || msg.ResolvedUserID == "" {
		service.ObserveAggregate(diagnostics.FamilyRequest, diagnostics.CategoryPolicy)
		return ctx, nil
	}
	bound, err := service.BindScope(ctx, diagnostics.Scope{OwnerID: msg.ResolvedUserID, CallerID: msg.ResolvedUserID, ConversationID: msg.ChatID, Domain: diagnostics.DomainPersonal, Private: true})
	if err != nil {
		service.ObserveAggregate(diagnostics.FamilyRequest, diagnostics.CategoryLocalResource)
	}
	ctx = bound
	trace := diagnostics.TraceFrom(ctx)
	trace.Source = "channel"
	ctx = diagnostics.WithTrace(ctx, trace)
	ctx, root := diagnostics.Begin(ctx, diagnostics.FamilyRequest, "channel_request")
	scope, ok := diagnostics.ScopeFrom(ctx)
	if !ok {
		return ctx, nil
	}
	request := &DiagnosticRequest{service: service, scope: scope, ctx: ctx, root: root}
	ctx = context.WithValue(ctx, diagnosticRequestKey{}, request)
	request.ctx = ctx
	return ctx, request
}

// Context returns the captured root context for all response delivery paths.
func (r *DiagnosticRequest) Context(fallback context.Context) context.Context {
	if r == nil {
		return fallback
	}
	return r.ctx
}

// Guard checks the original generation without adopting a newly cleared scope.
func (r *DiagnosticRequest) Guard(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r == nil || r.scope.Generation == 0 {
		return nil
	}
	return r.service.ValidateScope(ctx, r.scope)
}

// Finish records request processing separately from transport acknowledgement.
func (r *DiagnosticRequest) Finish(err error) {
	if r != nil {
		r.finished.Do(func() { diagnostics.End(r.ctx, r.root, diagnostics.DefaultResult(err)) })
	}
}

// Delivery records a concrete transport callback once. Nil errors without an
// actual native acknowledgement remain unverified instead of implying delivery.
func (r *DiagnosticRequest) Delivery(ctx context.Context, action string, send func(context.Context) (bool, error)) error {
	if r == nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := send(ctx)
		if service := diagnostics.ServiceFrom(ctx); service != nil && err != nil {
			service.ObserveAggregate(diagnostics.FamilyDelivery, diagnostics.CategoryUnknown)
		}
		return err
	}
	callCtx, observation := diagnostics.Begin(ctx, diagnostics.FamilyDelivery, action)
	if err := r.Guard(ctx); err != nil {
		result := diagnostics.DefaultResult(err)
		result.Outcome = diagnostics.OutcomeBlocked
		result.DispatchState = diagnostics.NotDispatched
		result.EffectKind = diagnostics.EffectNone
		result.EffectState = diagnostics.EffectStateNone
		result.Cause = &diagnostics.Cause{Category: diagnostics.CategoryPolicy, Code: "access_unavailable"}
		diagnostics.End(callCtx, observation, result)
		return err
	}
	ack, err := send(callCtx)
	result := diagnostics.DefaultResult(err)
	result.DispatchScope = "channel_message"
	result.DispatchState = diagnostics.Dispatched
	result.EffectKind = diagnostics.EffectRemoteWrite
	if ack && err == nil {
		result.Outcome, result.EffectState = diagnostics.OutcomeSucceeded, diagnostics.EffectConfirmed
		result.Verification, result.VerificationScope, result.VerifierRef, result.CheckedAt = diagnostics.VerificationVerified, diagnostics.VerifyProviderAck, "native-channel-ack-v1", time.Now().UTC()
	}
	if err != nil {
		result.Outcome = diagnostics.OutcomeUnknown
		result.Cause = &diagnostics.Cause{Category: diagnostics.CategoryUnknown, Code: "delivery_unconfirmed"}
	}
	var rejected rejectedDelivery
	if errors.As(err, &rejected) {
		result.Outcome, result.EffectKind, result.EffectState = diagnostics.OutcomeFailed, diagnostics.EffectNone, diagnostics.EffectStateNone
		result.Cause = &diagnostics.Cause{Category: diagnostics.CategoryProvider, Code: "provider_rejected"}
	}
	var blocked blockedDelivery
	if errors.As(err, &blocked) {
		result.Outcome = diagnostics.OutcomeBlocked
		result.DispatchState = diagnostics.NotDispatched
		result.EffectKind = diagnostics.EffectNone
		result.EffectState = diagnostics.EffectStateNone
		result.Cause = &diagnostics.Cause{Category: diagnostics.CategoryPolicy, Code: "access_unavailable"}
	}
	diagnostics.End(callCtx, observation, result)
	return err
}

// FinishSourceDiagnostics completes each original ingress in a merged request.
func FinishSourceDiagnostics(msg IncomingMessage, err error) {
	msg.Diagnostics.Finish(err)
	for _, source := range msg.SourceDiagnostics {
		source.Finish(err)
	}
}

// DiagnosticLocalDelivery verifies a host UI mutation only after its commit callback.
func DiagnosticLocalDelivery(ctx context.Context, action string, commit func() error) error {
	if err := GuardDiagnosticDelivery(ctx); err != nil {
		return err
	}
	callCtx, observation := diagnostics.Begin(ctx, diagnostics.FamilyDelivery, action)
	err := commit()
	result := diagnostics.DefaultResult(err)
	if err == nil {
		result.Outcome = diagnostics.OutcomeSucceeded
		result.DispatchScope = "local_ui"
		result.DispatchState = diagnostics.Dispatched
		result.EffectKind = diagnostics.EffectLocalWrite
		result.EffectState = diagnostics.EffectConfirmed
		result.Verification = diagnostics.VerificationVerified
		result.VerificationScope = diagnostics.VerifyAcceptancePredicate
		result.VerifierRef = "host-ui-commit-v1"
		result.CheckedAt = time.Now().UTC()
	}
	diagnostics.End(callCtx, observation, result)
	return err
}

// DiagnosticHTTPClient preserves client configuration and rechecks captured
// delivery authority at native HTTP admission, after request serialization.
func DiagnosticHTTPClient(client *http.Client) *http.Client {
	if client == nil {
		client = http.DefaultClient
	}
	cloned := *client
	base := cloned.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	cloned.Transport = diagnosticTransport{base: base}
	return &cloned
}

type diagnosticTransport struct{ base http.RoundTripper }

// RoundTrip revalidates the original private scope immediately before HTTP admission.
func (t diagnosticTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if err := GuardDiagnosticDelivery(request.Context()); err != nil {
		return nil, blockedDelivery{err}
	}
	return t.base.RoundTrip(request)
}
