package diagnosticruntime

import (
	"context"
	"errors"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/mcpclient"
	"github.com/iulita-ai/iulita/internal/remoteaccess"
)

func (r *Runtime) register(registry *diagnostics.CheckRegistry) error {
	definitions := []struct {
		id     string
		family diagnostics.Family
	}{
		{"journal_status", diagnostics.FamilyDiagnostic}, {"tool_configuration", diagnostics.FamilyLocal}, {"mcp_connection_status", diagnostics.FamilyMCP}, {"mcp_execution_status", diagnostics.FamilyMCP}, {"ssh_route_status", diagnostics.FamilySSH}, {"ssh_execution_status", diagnostics.FamilySSH}, {"model_profile_status", diagnostics.FamilyLLM}, {"google_account_status", diagnostics.FamilyGoogle}, {"slack_account_status", diagnostics.FamilySlack},
	}
	for _, definition := range definitions {
		if err := registry.Register(diagnostics.CheckDefinition{ID: definition.id, Revision: "v1", Family: definition.family, CostKnown: true, VerificationScope: diagnostics.VerifyResourceReadback, VerifierRef: verifier, ResourceRevision: r.revision, Run: r.local}); err != nil {
			return err
		}
	}
	active := []diagnostics.CheckDefinition{
		{ID: "mcp_connection_check", Revision: "v1", Family: diagnostics.FamilyMCP, External: true, MaxDispatches: 6, CostKnown: true, VerificationScope: diagnostics.VerifyResourceReadback, VerifierRef: "mcp-connection-v1", ResourceRevision: r.revision, Run: r.mcpCheck},
		{ID: "ssh_connectivity", Revision: "v2", Family: diagnostics.FamilySSH, External: true, MaxDispatches: 5, CostKnown: true, VerificationScope: diagnostics.VerifyProtocolResponse, VerifierRef: "ssh-authenticated-route-v2", ResourceRevision: r.sshCheckRevision, Run: r.sshCheck},
		{ID: "oauth_refresh", Revision: "v1", Family: diagnostics.FamilyMCP, Repair: true, External: true, MaxDispatches: 2, CostKnown: true, VerificationScope: diagnostics.VerifyResourceReadback, VerifierRef: "oauth-expiry-v1", ResourceRevision: r.revision, Run: r.refresh, Verify: r.verifyRefresh},
		{ID: "connection_reconnect", Revision: "v1", Family: diagnostics.FamilyMCP, Repair: true, External: true, MaxDispatches: 6, CostKnown: true, VerificationScope: diagnostics.VerifyResourceReadback, VerifierRef: "mcp-connection-v1", ResourceRevision: r.revision, Run: r.reconnect, Verify: r.verifyConnection},
		{ID: "retry_safe_read", Revision: "v1", Family: diagnostics.FamilyMCP, Repair: true, External: true, MaxDispatches: 6, CostKnown: true, VerificationScope: diagnostics.VerifyResourceReadback, VerifierRef: "mcp-connection-v1", ResourceRevision: r.revision, Run: r.mcpCheck, Verify: r.verifyConnection},
		{ID: "reconcile_operation", Revision: "v1", Family: diagnostics.FamilyDiagnostic, Repair: true, CostKnown: true, VerificationScope: diagnostics.VerifyResourceReadback, VerifierRef: "native-reconciliation-v1", ResourceRevision: r.revision, Run: r.local, Verify: r.verifyReconcile},
	}
	for i := range active {
		if err := registry.Register(active[i]); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runtime) mcpCheck(ctx context.Context, scope diagnostics.Scope, ref string, _ *diagnostics.DispatchBudget) (diagnostics.Result, error) {
	return r.mcpAction(ctx, scope, ref, "check")
}
func (r *Runtime) reconnect(ctx context.Context, scope diagnostics.Scope, ref string, _ *diagnostics.DispatchBudget) (diagnostics.Result, error) {
	return r.mcpAction(ctx, scope, ref, "reconnect")
}
func (r *Runtime) mcpAction(ctx context.Context, scope diagnostics.Scope, ref, action string) (diagnostics.Result, error) {
	target := parseReference(ref)
	if target.ResourceKind != "mcp_connection" || r.deps.MCP == nil {
		return failure(diagnostics.ErrInvalid), diagnostics.ErrInvalid
	}
	if !r.mcpCostKnown(ctx, scope, target.ResourceRef) {
		return failure(diagnostics.ErrUnavailable), diagnostics.ErrUnavailable
	}
	connection, err := r.deps.MCP.DiagnosticAction(ctx, r.nativeScope(ctx, scope), target.ResourceRef, action)
	if err != nil {
		return failure(err), err
	}
	if connection.Health != "ready" {
		return failure(mcpclient.ErrUnavailable), nil
	}
	result := checked()
	result.DispatchState = diagnostics.Dispatched
	result.VerifierRef = "mcp-connection-v1"
	result.CheckedAt = connection.CheckedAt
	return result, nil
}

func (r *Runtime) verifyConnection(ctx context.Context, scope diagnostics.Scope, ref string, _ *diagnostics.DispatchBudget, prior diagnostics.Result) (diagnostics.Result, error) {
	target := parseReference(ref)
	if target.ResourceKind != "mcp_connection" || r.deps.MCP == nil {
		return failure(diagnostics.ErrInvalid), diagnostics.ErrInvalid
	}
	state, err := r.deps.MCP.DiagnosticState(ctx, r.nativeScope(ctx, scope), target.ResourceRef)
	if err != nil {
		return failure(err), err
	}
	if !state.Enabled || !state.Ready || state.CheckedAt.IsZero() || state.CheckedAt.Before(prior.CheckedAt) {
		return failure(mcpclient.ErrUnavailable), nil
	}
	result := checked()
	result.VerifierRef = "mcp-connection-v1"
	return result, nil
}

func (r *Runtime) refresh(ctx context.Context, scope diagnostics.Scope, ref string, budget *diagnostics.DispatchBudget) (diagnostics.Result, error) {
	target := parseReference(ref)
	var err error
	if target.ResourceKind == "mcp_connection" && r.deps.MCP != nil {
		err = r.deps.MCP.DiagnosticRefresh(ctx, r.nativeScope(ctx, scope), target.ResourceRef)
	} else {
		provider, ok := r.deps.Providers[target.ResourceKind]
		if !ok || provider.Refresh == nil {
			return failure(diagnostics.ErrInvalid), diagnostics.ErrInvalid
		}
		err = provider.Refresh(ctx, scope, target.ResourceRef)
	}
	if err != nil {
		result := failure(err)
		if !errors.Is(err, mcpclient.ErrBusy) && !errors.Is(err, mcpclient.ErrDenied) && !errors.Is(err, diagnostics.ErrAuthorization) {
			result.Outcome = diagnostics.OutcomeUnknown
			result.DispatchState = diagnostics.DispatchUnknown
			result.EffectKind, result.EffectState = diagnostics.EffectRemoteWrite, diagnostics.EffectStateUnknown
		}
		return result, err
	}
	result := checked()
	result.VerifierRef = "oauth-expiry-v1"
	count, readErr := budget.Reservations(ctx)
	if readErr != nil {
		return failure(readErr), readErr
	}
	if count > 0 {
		result.DispatchState = diagnostics.Dispatched
		result.EffectKind, result.EffectState = diagnostics.EffectRemoteWrite, diagnostics.EffectConfirmed
	}
	return result, nil
}

func (r *Runtime) verifyRefresh(ctx context.Context, scope diagnostics.Scope, ref string, _ *diagnostics.DispatchBudget, prior diagnostics.Result) (diagnostics.Result, error) {
	target := parseReference(ref)
	valid := false
	if target.ResourceKind == "mcp_connection" && r.deps.MCP != nil {
		state, err := r.deps.MCP.DiagnosticState(ctx, r.nativeScope(ctx, scope), target.ResourceRef)
		if err != nil {
			return failure(err), err
		}
		valid = state.Enabled && state.AuthValid
	} else {
		provider, ok := r.deps.Providers[target.ResourceKind]
		if !ok || provider.VerifyRefresh == nil {
			return failure(diagnostics.ErrInvalid), diagnostics.ErrInvalid
		}
		verified, err := provider.VerifyRefresh(ctx, scope, target.ResourceRef)
		if err != nil {
			return failure(err), err
		}
		valid = verified
	}
	if !valid {
		return failure(diagnostics.ErrUnavailable), nil
	}
	result := checked()
	result.VerifierRef = "oauth-expiry-v1"
	result.DispatchState = prior.DispatchState
	result.EffectKind, result.EffectState = prior.EffectKind, prior.EffectState
	return result, nil
}

func (r *Runtime) verifyReconcile(ctx context.Context, scope diagnostics.Scope, ref string, _ *diagnostics.DispatchBudget, _ diagnostics.Result) (diagnostics.Result, error) {
	target := parseReference(ref)
	resolved := false
	switch target.ResourceKind {
	case "mcp_execution":
		execution, err := r.mcpExecution(ctx, scope, target.ResourceRef)
		if err != nil {
			return failure(err), err
		}
		resolved = execution.State == "succeeded" || execution.State == "failed" && execution.SideEffectState == "not_started"
	case "ssh_execution":
		execution, err := r.sshExecution(scope, target.ResourceRef)
		if err != nil {
			return failure(err), err
		}
		resolved = execution.ExitCode != nil || execution.ConnectionVerified
		if execution.State == "failed" {
			switch execution.ErrorStage {
			case "connect", "handshake", "credentials", "resolve", "admission":
				resolved = true
			}
		}
	default:
		return failure(diagnostics.ErrInvalid), diagnostics.ErrInvalid
	}
	if !resolved {
		result := failure(diagnostics.ErrUnavailable)
		result.Cause = &diagnostics.Cause{Category: diagnostics.CategoryUnknown, Code: "outcome_unknown"}
		return result, nil
	}
	result := checked()
	result.VerifierRef = "native-reconciliation-v1"
	return result, nil
}

func (r *Runtime) sshCheckRevision(ctx context.Context, scope diagnostics.Scope, ref string) (string, error) {
	target := parseReference(ref)
	if target.ResourceKind != "ssh_route" || r.deps.RemoteAccess == nil {
		return "", diagnostics.ErrNotFound
	}
	if err := r.scope(ctx, scope); err != nil {
		return "", err
	}
	revision, maximum, err := r.deps.RemoteAccess.DiagnosticRouteRevision(ctx, scope.OwnerID, target.ResourceRef)
	if err != nil {
		if errors.Is(err, remoteaccess.ErrDiagnosticRouteUnsupported) {
			return "", err
		}
		return "", diagnostics.ErrNotFound
	}
	if maximum > 6 {
		return "", diagnostics.ErrCapacity
	}
	return revision, nil
}

func (r *Runtime) sshCheck(ctx context.Context, scope diagnostics.Scope, ref string, _ *diagnostics.DispatchBudget) (diagnostics.Result, error) {
	target := parseReference(ref)
	if _, err := r.sshCheckRevision(ctx, scope, ref); err != nil {
		return failure(err), err
	}
	execution, err := r.deps.RemoteAccess.DiagnosticConnect(ctx, scope.OwnerID, target.ResourceRef, func(check context.Context, _ remoteaccess.Approval) (bool, error) {
		return check.Err() == nil, check.Err()
	})
	if err != nil {
		return failure(err), err
	}
	if !execution.ConnectionVerified {
		result := sshFailure(execution)
		return result, nil
	}
	result := checked()
	result.DispatchState = diagnostics.Dispatched
	result.VerificationScope = diagnostics.VerifyProtocolResponse
	result.VerifierRef = "ssh-authenticated-route-v2"
	result.CheckedAt = time.Now().UTC()
	result.NativeRef = &diagnostics.NativeRef{Kind: "ssh", ID: execution.ID}
	return result, nil
}

func sshFailure(execution remoteaccess.Execution) diagnostics.Result {
	result := failure(diagnostics.ErrUnavailable)
	result.DispatchScope = "ssh_connectivity"
	category, code := diagnostics.CategoryProvider, "provider_unavailable"
	switch execution.ErrorCode {
	case "authentication_rejected":
		category, code = diagnostics.CategoryAuthentication, "authentication_rejected"
	case "host_key_mismatch":
		category, code = diagnostics.CategoryProtocol, "host_key_mismatch"
	case "dns_failed":
		category, code = diagnostics.CategoryNetwork, "dns_failed"
	case "connection_refused":
		category, code = diagnostics.CategoryNetwork, "tcp_refused"
	case "connection_timeout":
		category, code = diagnostics.CategoryNetwork, "timeout"
	case "handshake_failed":
		category, code = diagnostics.CategoryNetwork, "handshake_failed"
	}
	result.Cause = &diagnostics.Cause{Category: category, Code: code, Stage: execution.ErrorStage, Hop: execution.ErrorHop}
	if execution.ID != "" {
		result.NativeRef = &diagnostics.NativeRef{Kind: "ssh", ID: execution.ID}
	}
	return diagnostics.Normalize(result)
}
