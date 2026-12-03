package mcpclient

import (
	"context"
	"fmt"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

type diagnosticActionKey struct{}

// DiagnosticState exposes bounded canonical control facts, never endpoint,
// credentials, item descriptions or external result content.
type DiagnosticState struct {
	BindingRevision string
	Enabled         bool
	HTTP            bool
	Ready           bool
	Stopped         bool
	OAuth           bool
	AuthValid       bool
	Busy            bool
	CheckedAt       time.Time
	Revision        int64
}

// DiagnosticState returns current owner authority and native health metadata.
func (s *Service) DiagnosticState(ctx context.Context, sc Scope, id string) (DiagnosticState, error) {
	if s.admit(ctx, sc) != nil {
		return DiagnosticState{}, ErrDenied
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.getLocked(sc, id)
	if err != nil {
		return DiagnosticState{}, err
	}
	busy := s.probes[id] != nil || s.refreshing[id] != nil
	for xid := range s.active {
		if s.executions[xid].ConnectionID == id {
			busy = true
		}
	}
	return DiagnosticState{BindingRevision: fmt.Sprintf("mcp-%d-%d", s.policy.Revision, c.DiagnosticEpoch), Enabled: s.policy.Enabled && !s.closed && !s.broken && c.Desired == "enabled", HTTP: c.Transport == "http", Ready: c.Health == "ready", Stopped: c.Health == "stopped", OAuth: c.OAuth != nil, AuthValid: c.AuthMode == "none" || c.AuthState == "valid" && (c.OAuth == nil || c.OAuth.Expiry.After(time.Now())), Busy: busy, CheckedAt: c.CheckedAt, Revision: c.Revision}, nil
}

// DiagnosticAction uses the existing native action without enabling disabled
// connections or interrupting an active invocation. HTTP sends remain bound to
// the caller's durable diagnostic budget, including negotiation and OAuth.
func (s *Service) DiagnosticAction(ctx context.Context, sc Scope, id, action string) (Connection, error) {
	if action != "check" && action != "reconnect" {
		return Connection{}, ErrInvalid
	}
	state, err := s.DiagnosticState(ctx, sc, id)
	if err != nil {
		return Connection{}, err
	}
	if !state.Enabled || !state.HTTP {
		return Connection{}, ErrUnavailable
	}
	if state.Busy {
		return Connection{}, ErrBusy
	}
	if !diagnostics.HasDispatchBudget(ctx) {
		return Connection{}, ErrDenied
	}
	return s.Action(context.WithValue(ctx, diagnosticActionKey{}, true), sc, id, action, state.Revision)
}

// DiagnosticRefresh uses native single-flight refresh without changing scopes
// or reviving disabled connections. It requires the caller's dispatch fence.
func (s *Service) DiagnosticRefresh(ctx context.Context, sc Scope, id string) error {
	state, err := s.DiagnosticState(ctx, sc, id)
	if err != nil {
		return err
	}
	if !state.Enabled || !state.HTTP || !state.OAuth {
		return ErrUnavailable
	}
	if state.Busy {
		return ErrBusy
	}
	if !diagnostics.HasDispatchBudget(ctx) {
		return ErrDenied
	}
	_, err = s.refreshAuth(context.WithValue(ctx, diagnosticActionKey{}, true), sc, id, state.Revision, false)
	return err
}

func diagnosticAction(ctx context.Context) bool {
	enabled, ok := ctx.Value(diagnosticActionKey{}).(bool)
	return ok && enabled
}

func (s *Service) diagnosticBusyLocked(id string) bool {
	for xid := range s.active {
		if s.executions[xid].ConnectionID == id {
			return true
		}
	}
	return s.probes[id] != nil
}
