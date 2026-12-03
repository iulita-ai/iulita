package remoteaccess

import (
	"context"
	"errors"
	"net/netip"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

const diagnosticConnectionLabel = "Authenticated SSH connectivity check; no remote command"

// ErrDiagnosticRouteUnsupported preserves the exact bounded probe subset.
var ErrDiagnosticRouteUnsupported = errors.New("diagnostic SSH requires one hop with a canonical numeric address")

type diagnosticStageKey struct{}
type diagnosticStageGuard func(context.Context, string, int) error
type diagnosticConnectionTransport struct {
	inner                 Transport
	service               *Service
	owner, route, binding string
}

func diagnosticStage(ctx context.Context, stage string, hop int) error {
	guard, ok := ctx.Value(diagnosticStageKey{}).(diagnosticStageGuard)
	if !ok || guard == nil || ctx.Err() != nil {
		return ErrDenied
	}
	return guard(ctx, stage, hop)
}

// Run rechecks native authority separately for every worker/control/native stage.
func (t diagnosticConnectionTransport) Run(ctx context.Context, request TransportRequest) (TransportResult, error) {
	if request.Operation != "diagnostic_connect" || request.Command != diagnosticConnectionLabel || !diagnostics.HasDispatchBudget(ctx) || t.service == nil || len(request.Endpoints) != 1 {
		return TransportResult{}, ErrDenied
	}
	switch t.inner.(type) {
	case *RPCTransport, NativeTransport, *NativeTransport:
	default:
		return TransportResult{}, ErrDenied
	}
	guard := diagnosticStageGuard(func(check context.Context, stage string, hop int) error {
		if (stage != "worker_execute" && stage != "worker_permit" && stage != "root_connect" && stage != "authenticate") || hop < 0 || hop > 1 {
			return ErrDenied
		}
		revision, _, err := t.service.DiagnosticRouteRevision(check, t.owner, t.route)
		if err != nil || revision != t.binding {
			return ErrDenied
		}
		return diagnostics.ReserveDispatch(check, 0)
	})
	ctx = context.WithValue(ctx, diagnosticStageKey{}, guard)
	request.Command = ""
	request.DiagnosticBinding = t.binding
	return t.inner.Run(ctx, request)
}

// DiagnosticConnect uses the configured native worker, pinned route and exact
// existing remote_exec grant. It never authenticates from the workstation or
// requests a shell session. Confirmation is supplied only by a hash-bound plan.
func (s *Service) DiagnosticConnect(ctx context.Context, owner, route string, confirm ConfirmFunc) (Execution, error) {
	binding, _, bindingErr := s.DiagnosticRouteRevision(ctx, owner, route)
	if bindingErr != nil {
		return Execution{}, bindingErr
	}
	s.mu.Lock()
	if s.closed || s.broken || s.transport == nil {
		s.mu.Unlock()
		return Execution{}, ErrDenied
	}
	transport := s.transport
	s.mu.Unlock()
	return s.executeWithTransport(ctx, Scope{OwnerID: owner, CallerID: "remote_exec"}, ExecuteRequest{RouteID: route, Command: diagnosticConnectionLabel, Operation: "diagnostic_connect", Capability: "exec", TimeoutSeconds: 30, ExpectedPlanHash: binding}, confirm, diagnosticConnectionTransport{inner: transport, service: s, owner: owner, route: route, binding: binding})
}

// DiagnosticRouteRevision validates the same credential/grant/host trust
// binding as native command admission without resolving or exposing secrets.
func (s *Service) DiagnosticRouteRevision(ctx context.Context, owner, route string) (revision string, maximum int, err error) {
	if ctx.Err() != nil {
		return "", 0, ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", 0, ErrDenied
	}
	approval, err := s.plan(Scope{OwnerID: owner, CallerID: "remote_exec"}, ExecuteRequest{RouteID: route, Command: diagnosticConnectionLabel, Operation: "diagnostic_connect", Capability: "exec", TimeoutSeconds: 30})
	if err != nil {
		return "", 0, err
	}
	if len(approval.Route.Hops) != 1 {
		return "", 0, ErrDiagnosticRouteUnsupported
	}
	address, parseErr := netip.ParseAddr(approval.Servers[0].Address)
	if parseErr != nil || address.Zone() != "" || address.String() != approval.Servers[0].Address {
		return "", 0, ErrDiagnosticRouteUnsupported
	}
	// One execute RPC, two one-shot permits, and two native stages. No DNS,
	// lease renewal, retries, remote command or forwarding is permitted.
	return approval.PlanHash, 5, nil
}
