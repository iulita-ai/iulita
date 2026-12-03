package diagnosticruntime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/mcpclient"
	"github.com/iulita-ai/iulita/internal/remoteaccess"
)

const verifier = "native-diagnostic-v1"

func (r *Runtime) nativeScope(ctx context.Context, scope diagnostics.Scope) mcpclient.Scope {
	native, ok := mcpclient.ScopeFrom(ctx)
	if r.deps.NativeMCPScope != nil {
		var err error
		native, err = r.deps.NativeMCPScope(ctx, scope)
		ok = err == nil
	}
	if !ok || !native.Private || native.OwnerID != scope.OwnerID || native.ConversationID != scope.ConversationID {
		return mcpclient.Scope{}
	}
	return native
}
func reference(target Target) string {
	if target.ResourceRef == "" {
		return target.ResourceKind
	}
	return target.ResourceKind + ":" + target.ResourceRef
}
func parseReference(ref string) Target {
	kind, id, _ := strings.Cut(ref, ":")
	return Target{ResourceKind: kind, ResourceRef: id}
}

func (r *Runtime) resolve(ctx context.Context, scope diagnostics.Scope, target Target) (Target, string, error) {
	if target.OperationID != "" {
		if target.ResourceKind != "" || target.ResourceRef != "" {
			return Target{}, "", diagnostics.ErrInvalid
		}
		reader, err := diagnostics.NewService(r.deps.Repository, r.deps.Cipher, diagnostics.Options{Explain: true})
		if err != nil {
			return Target{}, "", err
		}
		observation, err := reader.Read(ctx, scope, target.OperationID)
		if err != nil {
			return Target{}, "", diagnostics.ErrNotFound
		}
		if observation.Result.NativeRef == nil {
			return Target{ResourceKind: "journal"}, observation.RootID, nil
		}
		switch observation.Result.NativeRef.Kind {
		case "ssh":
			target = Target{ResourceKind: "ssh_execution", ResourceRef: observation.Result.NativeRef.ID}
		case "mcp":
			target = Target{ResourceKind: "mcp_execution", ResourceRef: observation.Result.NativeRef.ID}
		default:
			return Target{ResourceKind: "journal"}, observation.RootID, nil
		}
		if _, err = r.revision(ctx, scope, reference(target)); err != nil {
			return Target{}, "", err
		}
		return target, observation.RootID, nil
	}
	if target.ResourceKind == "" {
		target.ResourceKind = "journal"
	}
	if len(target.ResourceRef) > 96 || strings.ContainsAny(target.ResourceRef, "/\\\x00\r\n ") {
		return Target{}, "", diagnostics.ErrInvalid
	}
	if _, err := r.revision(ctx, scope, reference(target)); err != nil {
		return Target{}, "", err
	}
	return target, uuid.NewString(), nil
}

func (r *Runtime) revision(ctx context.Context, scope diagnostics.Scope, ref string) (string, error) {
	if err := r.scope(ctx, scope); err != nil {
		return "", err
	}
	target := parseReference(ref)
	switch target.ResourceKind {
	case "journal":
		if target.ResourceRef != "" {
			return "", diagnostics.ErrInvalid
		}
		return fmt.Sprintf("journal-%d", scope.Generation), nil
	case "mcp_connection":
		if r.deps.MCP == nil {
			return "", diagnostics.ErrNotFound
		}
		state, err := r.deps.MCP.DiagnosticState(ctx, r.nativeScope(ctx, scope), target.ResourceRef)
		if err != nil {
			return "", diagnostics.ErrNotFound
		}
		return state.BindingRevision, nil
	case "mcp_execution":
		x, err := r.mcpExecution(ctx, scope, target.ResourceRef)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("mcp-execution-%s", x.ID), nil
	case "ssh_route":
		return r.sshRouteRevision(scope, target.ResourceRef)
	case "ssh_execution":
		x, err := r.sshExecution(scope, target.ResourceRef)
		if err != nil {
			return "", err
		}
		return "ssh-execution-" + x.ID, nil
	case "model_profile":
		if r.deps.Models == nil {
			return "", diagnostics.ErrNotFound
		}
		state, err := r.deps.Models.DiagnosticProfile(ctx, scope.OwnerID, target.ResourceRef)
		if err != nil {
			return "", diagnostics.ErrNotFound
		}
		return state.BindingRevision, nil
	case "tool_binding", "google_account", "slack_account":
		provider, ok := r.deps.Providers[target.ResourceKind]
		if !ok || provider.State == nil {
			return "", diagnostics.ErrNotFound
		}
		state, err := provider.State(ctx, scope, target.ResourceRef)
		if err != nil {
			return "", diagnostics.ErrNotFound
		}
		return state.BindingRevision, nil
	}
	return "", diagnostics.ErrNotFound
}

func (r *Runtime) sshRouteRevision(scope diagnostics.Scope, id string) (string, error) {
	if r.deps.RemoteAccess == nil {
		return "", diagnostics.ErrNotFound
	}
	snapshot := r.deps.RemoteAccess.Snapshot(remoteaccess.Scope{OwnerID: scope.OwnerID, CallerID: "dashboard"})
	route, ok := snapshot.Routes[id]
	if !ok {
		return "", diagnostics.ErrNotFound
	}
	version := fmt.Sprintf("route-%d", route.Revision)
	for _, hop := range route.Hops {
		server, sok := snapshot.Servers[hop.ServerID]
		identity, iok := snapshot.Identities[hop.IdentityID]
		if !sok || !iok {
			return "", diagnostics.ErrNotFound
		}
		version += fmt.Sprintf("-%d-%d", server.Revision, identity.Revision)
	}
	return version, nil
}

func (r *Runtime) sshExecution(scope diagnostics.Scope, id string) (remoteaccess.Execution, error) {
	if r.deps.RemoteAccess == nil {
		return remoteaccess.Execution{}, diagnostics.ErrNotFound
	}
	snapshot := r.deps.RemoteAccess.Snapshot(remoteaccess.Scope{OwnerID: scope.OwnerID, CallerID: "dashboard"})
	execution, ok := snapshot.Executions[id]
	if !ok {
		return remoteaccess.Execution{}, diagnostics.ErrNotFound
	}
	return execution, nil
}
func (r *Runtime) mcpExecution(ctx context.Context, scope diagnostics.Scope, id string) (mcpclient.Execution, error) {
	if r.deps.MCP == nil {
		return mcpclient.Execution{}, diagnostics.ErrNotFound
	}
	snapshot, err := r.deps.MCP.Snapshot(ctx, r.nativeScope(ctx, scope))
	if err != nil {
		return mcpclient.Execution{}, diagnostics.ErrNotFound
	}
	for i := range snapshot.Executions {
		if snapshot.Executions[i].ID == id {
			return snapshot.Executions[i], nil
		}
	}
	return mcpclient.Execution{}, diagnostics.ErrNotFound
}

func checked() diagnostics.Result {
	return diagnostics.Result{Outcome: diagnostics.OutcomeSucceeded, DispatchScope: "diagnostic_read", DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationVerified, VerificationScope: diagnostics.VerifyResourceReadback, VerifierRef: verifier, CheckedAt: time.Now().UTC()}
}
func failure(err error) diagnostics.Result {
	result := diagnostics.DefaultResult(err)
	result.Outcome = diagnostics.OutcomeFailed
	result.DispatchScope = "diagnostic_check"
	result.EffectKind, result.EffectState = diagnostics.EffectNone, diagnostics.EffectStateNone
	result.Cause = &diagnostics.Cause{Category: diagnostics.CategoryProvider, Code: "provider_unavailable"}
	return result
}
func fact(key string, value bool) diagnostics.Fact {
	return diagnostics.Fact{Key: key, Bool: &value, Visibility: diagnostics.VisibilityOwner, Provenance: "native_control"}
}

func (r *Runtime) local(ctx context.Context, scope diagnostics.Scope, ref string, _ *diagnostics.DispatchBudget) (diagnostics.Result, error) {
	if _, err := r.revision(ctx, scope, ref); err != nil {
		return failure(err), err
	}
	target := parseReference(ref)
	result := checked()
	switch target.ResourceKind {
	case "mcp_connection":
		state, err := r.deps.MCP.DiagnosticState(ctx, r.nativeScope(ctx, scope), target.ResourceRef)
		if err != nil {
			return failure(err), err
		}
		result.Facts = []diagnostics.Fact{fact("credential_configured", state.OAuth || state.AuthValid), fact("scope_granted", state.Enabled)}
	case "model_profile":
		state, err := r.deps.Models.DiagnosticProfile(ctx, scope.OwnerID, target.ResourceRef)
		if err != nil {
			return failure(err), err
		}
		result.Facts = []diagnostics.Fact{fact("credential_configured", state.Configured), fact("scope_granted", !state.Suspended)}
	case "tool_binding", "google_account", "slack_account":
		provider := r.deps.Providers[target.ResourceKind]
		state, err := provider.State(ctx, scope, target.ResourceRef)
		if err != nil {
			return failure(err), err
		}
		if target.ResourceKind == "tool_binding" {
			result.Facts = []diagnostics.Fact{fact("tool_enabled", state.Authorized), fact("tool_available", state.Configured && state.Authorized)}
		} else {
			result.Facts = []diagnostics.Fact{fact("credential_configured", state.Configured), fact("scope_granted", state.Authorized)}
		}
	case "mcp_execution":
		x, err := r.mcpExecution(ctx, scope, target.ResourceRef)
		if err != nil {
			return failure(err), err
		}
		result.NativeRef = &diagnostics.NativeRef{Kind: "mcp", ID: x.ID}
	case "ssh_execution":
		x, err := r.sshExecution(scope, target.ResourceRef)
		if err != nil {
			return failure(err), err
		}
		result.NativeRef = &diagnostics.NativeRef{Kind: "ssh", ID: x.ID}
	}
	return result, nil
}

func (r *Runtime) selectSteps(ctx context.Context, scope diagnostics.Scope, target Target, intent string) ([]diagnostics.StepRequest, error) {
	ref := reference(target)
	id := "journal_status"
	switch target.ResourceKind {
	case "journal":
	case "tool_binding":
		id = "tool_configuration"
	case "model_profile":
		id = "model_profile_status"
	case "ssh_route":
		id = "ssh_route_status"
		if intent == "verify" {
			if _, err := r.sshCheckRevision(ctx, scope, ref); err != nil {
				return nil, err
			}
			id = "ssh_connectivity"
		}
	case "google_account", "slack_account":
		id = target.ResourceKind + "_status"
		if intent == "verify" && r.options.Recovery {
			provider := r.deps.Providers[target.ResourceKind]
			state, err := provider.State(ctx, scope, target.ResourceRef)
			if err != nil {
				return nil, diagnostics.ErrNotFound
			}
			if state.RefreshPossible && provider.Refresh != nil {
				id = "oauth_refresh"
			}
		}
	case "mcp_execution", "ssh_execution":
		id = target.ResourceKind + "_status"
		if intent == "verify" && r.options.Recovery {
			id = "reconcile_operation"
		}
	case "mcp_connection":
		id = "mcp_connection_status"
		if intent == "verify" {
			state, err := r.deps.MCP.DiagnosticState(ctx, r.nativeScope(ctx, scope), target.ResourceRef)
			if err != nil {
				return nil, diagnostics.ErrNotFound
			}
			if !state.Enabled || !state.HTTP || state.Busy {
				return nil, diagnostics.ErrUnavailable
			}
			if !r.mcpCostKnown(ctx, scope, target.ResourceRef) {
				return nil, diagnostics.ErrUnavailable
			}
			id = "mcp_connection_check"
			switch {
			case r.options.Recovery && !state.AuthValid && state.OAuth:
				id = "oauth_refresh"
			case r.options.Recovery && state.Stopped:
				id = "connection_reconnect"
			case r.options.Recovery && !state.Ready:
				id = "retry_safe_read"
			}
		}
	default:
		return nil, diagnostics.ErrInvalid
	}
	return []diagnostics.StepRequest{{DefinitionID: id, ResourceRef: ref}}, nil
}

// Capabilities returns only checks for the exact authorized target. Unsupported
// probes remain explicit rather than gaining arbitrary transport authority.
func (r *Runtime) Capabilities(ctx context.Context, scope diagnostics.Scope, target Target) (Capabilities, error) {
	if err := r.scope(ctx, scope); err != nil {
		return Capabilities{}, err
	}
	resolved, _, err := r.resolve(ctx, scope, target)
	if err != nil {
		return Capabilities{}, err
	}
	steps, err := r.selectSteps(ctx, scope, resolved, "inspect")
	if err != nil {
		return Capabilities{}, err
	}
	result := Capabilities{Active: r.options.Active, Recovery: r.options.Recovery, Target: target, Checks: []Capability{{ID: steps[0].DefinitionID, Family: familyForTarget(resolved), Supported: true}}}
	switch resolved.ResourceKind {
	case "mcp_connection":
		state, stateErr := r.deps.MCP.DiagnosticState(ctx, r.nativeScope(ctx, scope), resolved.ResourceRef)
		if stateErr != nil {
			return Capabilities{}, diagnostics.ErrNotFound
		}
		allowed := state.Enabled && state.HTTP && !state.Busy
		known := r.mcpCostKnown(ctx, scope, resolved.ResourceRef)
		allowed = allowed && known
		reason := "native_connection_unavailable"
		if !known {
			reason = "unknown_cost"
		}
		result.Checks = append(result.Checks, Capability{ID: "mcp_connection_check", Family: diagnostics.FamilyMCP, Supported: allowed, External: true, CostKnown: known, MaxDispatches: 6, Reason: unsupportedReason(allowed, reason)})
		if r.options.Recovery {
			for _, id := range []string{"oauth_refresh", "connection_reconnect", "retry_safe_read"} {
				supported := allowed
				if id == "oauth_refresh" {
					supported = supported && state.OAuth
				}
				maximum := 6
				if id == "oauth_refresh" {
					maximum = 2
				}
				result.Checks = append(result.Checks, Capability{ID: id, Family: diagnostics.FamilyMCP, Repair: true, Supported: supported, External: true, CostKnown: known, MaxDispatches: maximum, Reason: unsupportedReason(supported, reason)})
			}
		}
	case "mcp_execution", "ssh_execution":
		if r.options.Recovery {
			result.Checks = append(result.Checks, Capability{ID: "reconcile_operation", Family: familyForTarget(resolved), Repair: true, Supported: true})
		}
	case "ssh_route":
		_, checkErr := r.sshCheckRevision(ctx, scope, reference(resolved))
		reason := "native_route_or_budget_unavailable"
		if errors.Is(checkErr, remoteaccess.ErrDiagnosticRouteUnsupported) {
			reason = "ssh_probe_requires_single_numeric_hop"
		}
		result.Checks = append(result.Checks, Capability{ID: "ssh_connectivity", Family: diagnostics.FamilySSH, Supported: checkErr == nil, External: true, MaxDispatches: 5, Reason: unsupportedReason(checkErr == nil, reason)})
	case "google_account", "slack_account":
		provider := r.deps.Providers[resolved.ResourceKind]
		state, stateErr := provider.State(ctx, scope, resolved.ResourceRef)
		if stateErr != nil {
			return Capabilities{}, diagnostics.ErrNotFound
		}
		if r.options.Recovery && provider.Refresh != nil {
			result.Checks = append(result.Checks, Capability{ID: "oauth_refresh", Family: provider.Family, Repair: true, Supported: state.RefreshPossible, External: true, MaxDispatches: provider.MaxRefreshDispatches, Reason: unsupportedReason(state.RefreshPossible, "native_recovery_unavailable")})
		}
	default:
		result.Checks = append(result.Checks, Capability{ID: "external_probe", Family: familyForTarget(resolved), Supported: false, Reason: "no_reviewed_bounded_probe"})
	}
	for i := range result.Checks {
		if !result.Checks[i].External || resolved.ResourceKind != "mcp_connection" {
			result.Checks[i].CostKnown = true
		}
	}
	return result, nil
}

func (r *Runtime) mcpCostKnown(ctx context.Context, scope diagnostics.Scope, ref string) bool {
	return r.deps.MCPReadCostKnown != nil && r.deps.MCPReadCostKnown(ctx, scope, ref)
}
func unsupportedReason(supported bool, reason string) string {
	if supported {
		return ""
	}
	return reason
}
func familyForTarget(target Target) diagnostics.Family {
	switch target.ResourceKind {
	case "mcp_connection", "mcp_execution":
		return diagnostics.FamilyMCP
	case "ssh_route", "ssh_execution":
		return diagnostics.FamilySSH
	case "model_profile":
		return diagnostics.FamilyLLM
	case "google_account":
		return diagnostics.FamilyGoogle
	case "slack_account":
		return diagnostics.FamilySlack
	default:
		return diagnostics.FamilyDiagnostic
	}
}
