package telegrambusiness

import (
	"context"
	"errors"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

type diagnosticScopes interface {
	DiagnosticScope(context.Context, Scope) (diagnostics.Scope, error)
}

// SetDiagnostics attaches an isolated sink; business metadata never enters the global event bus.
func (s *Service) SetDiagnostics(service *diagnostics.Service) { s.diagnostics = service }

// DiagnosticScope resolves native opaque identity under current owner authority.
// The repository owns lifecycle generations and never synthesizes legacy chat IDs.
func (s *Service) DiagnosticScope(ctx context.Context, scope Scope) (diagnostics.Scope, error) {
	if s.repo == nil || scope.validate() != nil {
		return diagnostics.Scope{}, ErrDenied
	}
	if repository, ok := s.repo.(diagnosticScopes); ok {
		return repository.DiagnosticScope(ctx, scope)
	}
	return diagnostics.Scope{}, ErrUnavailable
}

type businessDiagnostic struct {
	ctx            context.Context
	observation    diagnostics.Observation
	service        *diagnostics.Service
	active         bool
	peerRestricted bool
}

func (s *Service) beginDiagnostic(ctx context.Context, scope Scope, action string) (context.Context, businessDiagnostic) {
	if s.diagnostics == nil || !s.diagnostics.ObserveEnabled() {
		return ctx, businessDiagnostic{}
	}
	native, err := s.DiagnosticScope(ctx, scope)
	if err != nil {
		s.diagnostics.ObserveAggregate(diagnostics.FamilySecretary, businessCause(err).Category)
		return ctx, businessDiagnostic{}
	}
	ctx = diagnostics.WithService(ctx, s.diagnostics)
	if captured, ok := diagnostics.ScopeFrom(ctx); ok && captured.Domain == diagnostics.DomainSecretary && captured.OwnerID == native.OwnerID && captured.ResourceID == native.ResourceID && captured.ConversationID == native.ConversationID {
		native = captured
	}
	ctx = diagnostics.WithScope(ctx, native)
	trace := diagnostics.TraceFrom(ctx)
	trace.Source = "service"
	ctx = diagnostics.WithTrace(ctx, trace)
	callCtx, observation := diagnostics.Begin(ctx, diagnostics.FamilySecretary, action)
	return callCtx, businessDiagnostic{ctx: callCtx, observation: observation, service: s.diagnostics, active: true, peerRestricted: scope.PeerID != 0 && native.ConversationID == native.ResourceID}
}

func (s *Service) beginKeyDiagnostic(ctx context.Context, key Key, peer int64, action string) (context.Context, businessDiagnostic) {
	if s.diagnostics == nil || !s.diagnostics.ObserveEnabled() {
		return ctx, businessDiagnostic{}
	}
	if s.repo == nil || key.Validate() != nil {
		s.diagnostics.ObserveAggregate(diagnostics.FamilySecretary, diagnostics.CategoryPolicy)
		return ctx, businessDiagnostic{}
	}
	state, err := s.repo.Get(ctx, key)
	if err != nil || state == nil || state.Connection.OwnerID == "" {
		s.diagnostics.ObserveAggregate(diagnostics.FamilySecretary, diagnostics.CategoryPolicy)
		return ctx, businessDiagnostic{}
	}
	return s.beginDiagnostic(ctx, Scope{Key: key, OwnerID: state.Connection.OwnerID, PeerID: peer}, action)
}

func businessCause(err error) *diagnostics.Cause {
	cause := &diagnostics.Cause{Category: diagnostics.CategoryUnknown, Code: "native_failure"}
	switch {
	case errors.Is(err, ErrDenied), errors.Is(err, ErrStale):
		cause.Category, cause.Code = diagnostics.CategoryPolicy, "policy_denied"
	case errors.Is(err, ErrLiveWritesDisabled):
		cause.Category, cause.Code = diagnostics.CategoryConfiguration, "not_configured"
	case errors.Is(err, ErrQuota):
		cause.Category, cause.Code = diagnostics.CategoryLocalResource, "quota_exhausted"
	case errors.Is(err, ErrUnsupported):
		cause.Category, cause.Code = diagnostics.CategoryConfiguration, "unsupported_diagnostic"
	case errors.Is(err, ErrUnavailable):
		cause.Category, cause.Code = diagnostics.CategoryLocalResource, "execution_unavailable"
	case errors.Is(err, context.Canceled):
		cause.Category, cause.Code = diagnostics.CategoryCancellation, "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		cause.Category, cause.Code = diagnostics.CategoryNetwork, "timeout"
	case errors.Is(err, ErrUnknownOutcome):
		cause.Code = "outcome_unknown"
	}
	return cause
}

func (d businessDiagnostic) finish(err error, result *diagnostics.Result) {
	if !d.active {
		return
	}
	native := diagnostics.DefaultResult(err)
	if result != nil {
		native = result.Clone()
	}
	if d.peerRestricted {
		native.NativeRef = nil
		native.Facts = nil
		native.CauseEvidence = nil
	}
	if err != nil {
		native.Cause = businessCause(err)
		if native.Outcome == diagnostics.OutcomeUnverified {
			native.Outcome = diagnostics.OutcomeFailed
		}
		if errors.Is(err, ErrUnknownOutcome) {
			native.Outcome, native.DispatchState, native.EffectKind, native.EffectState = diagnostics.OutcomeUnknown, diagnostics.Dispatched, diagnostics.EffectRemoteWrite, diagnostics.EffectStateUnknown
		}
		if errors.Is(err, ErrDenied) || errors.Is(err, ErrStale) || errors.Is(err, ErrLiveWritesDisabled) {
			native.Outcome, native.DispatchState, native.EffectKind, native.EffectState = diagnostics.OutcomeBlocked, diagnostics.NotDispatched, diagnostics.EffectNone, diagnostics.EffectStateNone
		}
	}
	diagnostics.End(d.ctx, d.observation, native)
}

func businessStoredProof(id string) *diagnostics.Result {
	return &diagnostics.Result{Outcome: diagnostics.OutcomeSucceeded, DispatchScope: "business_control", DispatchState: diagnostics.Dispatched, EffectKind: diagnostics.EffectLocalWrite, EffectState: diagnostics.EffectConfirmed, Verification: diagnostics.VerificationVerified, VerificationScope: diagnostics.VerifyAcceptancePredicate, VerifierRef: "business-control-commit-v1", CheckedAt: time.Now().UTC(), NativeRef: &diagnostics.NativeRef{Kind: "secretary", ID: id}}
}

func businessActionProof(action *Action) *diagnostics.Result {
	if action == nil {
		return nil
	}
	r := diagnostics.DefaultResult(nil)
	r.NativeRef = &diagnostics.NativeRef{Kind: "secretary", ID: action.ID}
	switch action.State {
	case "sent":
		r.Outcome, r.DispatchState, r.EffectKind, r.EffectState = diagnostics.OutcomeSucceeded, diagnostics.Dispatched, diagnostics.EffectRemoteWrite, diagnostics.EffectConfirmed
		r.Verification, r.VerificationScope, r.VerifierRef, r.CheckedAt = diagnostics.VerificationVerified, diagnostics.VerifyProviderAck, "business-api-ack-v1", time.Now().UTC()
	case "unknown", "dispatching":
		r.Outcome, r.DispatchState, r.EffectKind, r.EffectState = diagnostics.OutcomeUnknown, diagnostics.Dispatched, diagnostics.EffectRemoteWrite, diagnostics.EffectStateUnknown
	case "failed":
		r.Outcome, r.DispatchState, r.EffectKind, r.EffectState = diagnostics.OutcomeFailed, diagnostics.Dispatched, diagnostics.EffectNone, diagnostics.EffectStateNone
	case "approved", "prepared":
		r = *businessStoredProof(action.ID)
	}
	return &r
}
