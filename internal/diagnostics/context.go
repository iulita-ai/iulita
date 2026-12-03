package diagnostics

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type contextKey uint8

const (
	scopeKey contextKey = iota
	serviceKey
	traceKey
)

// Trace links a host invocation to its root request and parent attempt.
type Trace struct {
	RootID          string
	OperationID     string
	ParentAttemptID string
	Source          string
}

// WithScope attaches a scope obtained from authenticated host authority.
func WithScope(ctx context.Context, scope Scope) context.Context {
	return context.WithValue(ctx, scopeKey, scope)
}

// ScopeFrom returns a valid private scope from the host context.
func ScopeFrom(ctx context.Context) (Scope, bool) {
	s, ok := ctx.Value(scopeKey).(Scope)
	return s, ok && s.Valid()
}

// WithService attaches the bounded diagnostic service to an execution context.
func WithService(ctx context.Context, service *Service) context.Context {
	return context.WithValue(ctx, serviceKey, service)
}

// ServiceFrom returns the attached service, or nil when observation is unavailable.
func ServiceFrom(ctx context.Context) *Service {
	s, ok := ctx.Value(serviceKey).(*Service)
	if !ok {
		return nil
	}
	return s
}

// WithTrace attaches host-owned correlation metadata without granting execution rights.
func WithTrace(ctx context.Context, trace Trace) context.Context {
	return context.WithValue(ctx, traceKey, trace)
}

// TraceFrom returns correlation metadata, or an empty trace when none is attached.
func TraceFrom(ctx context.Context) Trace {
	t, ok := ctx.Value(traceKey).(Trace)
	if !ok {
		return Trace{}
	}
	return t
}

// Begin allocates only local observation IDs. Admission, consent and effects
// remain the responsibility of the original executor.
func Begin(ctx context.Context, family Family, action string) (context.Context, Observation) {
	return BeginAt(ctx, family, action, time.Time{})
}

// BeginAt preserves a host-captured attempt start when an existing native
// receipt callback reports the call after it returns. It accepts no model time.
func BeginAt(ctx context.Context, family Family, action string, started time.Time) (context.Context, Observation) {
	now := time.Now().UTC()
	if service := ServiceFrom(ctx); service != nil {
		now = service.now()
	}
	if started.IsZero() || started.After(now) {
		started = now
	}
	trace := TraceFrom(ctx)
	if !opaqueID(trace.RootID) {
		trace.RootID = uuid.NewString()
	}
	operation := uuid.NewString()
	scope, _ := ScopeFrom(ctx)
	observation := Observation{SchemaVersion: SchemaVersion, Scope: scope, RootID: trace.RootID, OperationID: operation, AttemptID: uuid.NewString(), ParentAttemptID: trace.ParentAttemptID, Source: trace.Source, Family: family, Action: action, Lifecycle: LifecycleRunning, StartedAt: started, ObservedAt: now, Sequence: 1, Quality: QualityPartial, Result: DefaultResult(nil)}
	observation.Result.Outcome = OutcomePending
	if observation.Source == "" {
		observation.Source = "assistant"
	}
	if service := ServiceFrom(ctx); service != nil && service.ObserveEnabled() && scope.Valid() {
		observation.ProcessID = service.processID
		service.Observe(ctx, observation)
	}
	child := Trace{RootID: trace.RootID, OperationID: operation, ParentAttemptID: observation.AttemptID, Source: trace.Source}
	return WithTrace(ctx, child), observation
}

// End observes exactly the returned result. It never retries or invokes the
// tool, and a persistence failure cannot turn into execution authority.
func End(ctx context.Context, observation Observation, result Result) Observation {
	now := time.Now().UTC()
	if service := ServiceFrom(ctx); service != nil {
		now = service.now()
	}
	observation.FinishedAt, observation.ObservedAt = now, now
	observation.Sequence++
	observation.Result = Normalize(result)
	observation.Lifecycle = LifecycleReturned
	if result.Outcome == OutcomeCancelled {
		observation.Lifecycle = LifecycleCancelled
	}
	if result.Outcome == OutcomeFailed {
		observation.Lifecycle = LifecycleFailed
	}
	observation.Quality = QualityComplete
	if result.Outcome == OutcomeUnverified || result.Outcome == OutcomeUnknown {
		observation.Quality = QualityPartial
	}
	if service := ServiceFrom(ctx); service != nil {
		// Cancellation ends execution, not the right to record its bounded
		// outcome. This only enqueues telemetry; the writer still rechecks the
		// current epoch/tombstone and can never revive cleared history.
		service.Observe(context.WithoutCancel(ctx), observation)
	}
	return observation
}

// BindScope captures the durable epoch once at authenticated ingress. On a
// storage error the caller can continue with transient observation, but may not
// treat an uncaptured generation as permission to persist.
func (s *Service) BindScope(ctx context.Context, scope Scope) (context.Context, error) {
	if !scope.Valid() {
		return ctx, ErrInvalid
	}
	if s != nil && (s.options.Persist || s.options.Explain) && s.repo != nil && s.cipher != nil {
		generation, err := s.repo.Epoch(ctx, scope)
		if err != nil {
			return WithService(WithScope(ctx, scope), s), err
		}
		scope.Generation = generation
	}
	return WithService(WithScope(ctx, scope), s), nil
}
