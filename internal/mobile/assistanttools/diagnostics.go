package assistanttools

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/mobile/engine"
	"github.com/iulita-ai/iulita/internal/skill"
)

type diagnosticCaptureKey struct{}
type diagnosticCapture struct{ result *diagnostics.Result }

// These repository callbacks return only after their fenced transaction commits.
// This proof covers that declared local operation, not a remote delivery.
func reportMobileRepositoryResult(ctx context.Context, text string, err error, written bool) (string, error) {
	if capture, ok := ctx.Value(diagnosticCaptureKey{}).(*diagnosticCapture); ok {
		result := diagnostics.DefaultResult(err)
		if err == nil {
			result = diagnostics.Success(diagnostics.VerifyAcceptancePredicate, "mobile-repository-txn-v1", time.Now().UTC())
			result.DispatchState = diagnostics.NotDispatched
			if written {
				result.DispatchState, result.EffectKind, result.EffectState = diagnostics.Dispatched, diagnostics.EffectLocalWrite, diagnostics.EffectConfirmed
			}
		}
		capture.result = &result
	}
	return text, err
}

// This hook is called only at the reviewed account adapter's read-error branch.
// It does not inspect arbitrary JSON or turn a remote status string into proof.
func reportMobileReadFailure(ctx context.Context, err error) {
	if capture, ok := ctx.Value(diagnosticCaptureKey{}).(*diagnosticCapture); ok {
		if capture.result != nil {
			return
		}
		result := diagnostics.DefaultResult(err)
		result.EffectKind, result.EffectState = diagnostics.EffectNone, diagnostics.EffectStateNone
		capture.result = &result
	}
}

func observeMobileTool(tool engine.Tool, registry *skill.Registry, service *diagnostics.Service) engine.Tool {
	if registry == nil || tool.Execute == nil {
		return tool
	}
	original, ok := registry.Get(tool.Definition.Name)
	if !ok {
		return tool
	}
	execute := tool.Execute
	executeResult := tool.ExecuteResult
	tool.StrictDiagnosticProof = service != nil && service.ExplainEnabled()
	tool.RequiredDiagnosticProof = func(input json.RawMessage) diagnostics.VerificationScope {
		if declared, ok := original.(skill.DiagnosticProofDeclarer); ok {
			return declared.RequiredDiagnosticProof(input)
		}
		return diagnostics.VerifyAcceptancePredicate
	}
	tool.NormalizeResult = func(ctx context.Context, input json.RawMessage, text string, err error) *diagnostics.Result {
		if reporter, ok := original.(skill.DiagnosticReporter); ok {
			return reporter.DiagnosticResult(ctx, input, text, err)
		}
		return nil
	}
	tool.ExecuteResult = func(ctx context.Context, fence conversations.Fence, input json.RawMessage) (skill.Result, error) {
		if service != nil {
			ctx = diagnostics.WithService(ctx, service)
		}
		// Fence generation is captured by the native coordinator. Reloading it
		// here would let an old completion attach to a newly cleared conversation.
		ctx = diagnostics.WithScope(ctx, diagnostics.Scope{OwnerID: fence.OwnerID, CallerID: fence.OwnerID, ConversationID: fence.ConversationID, Domain: diagnostics.DomainMobile, Generation: fence.Generation, Private: true})
		trace := diagnostics.TraceFrom(ctx)
		if trace.RootID == "" {
			trace.RootID = fence.TurnID
		}
		trace.Source = "mobile"
		ctx = diagnostics.WithTrace(ctx, trace)
		capture := &diagnosticCapture{}
		ctx = context.WithValue(ctx, diagnosticCaptureKey{}, capture)
		return skill.InvokeFunc(ctx, original, input, func(ctx context.Context) (skill.Result, error) {
			var result skill.Result
			var err error
			if executeResult != nil {
				result, err = executeResult(ctx, fence, input)
			} else {
				result.Text, err = execute(ctx, fence, input)
			}
			native := result.Diagnostic
			if native == nil {
				native = capture.result
			}
			var rejection engine.Rejection
			if errors.As(err, &rejection) {
				blocked := diagnostics.Result{Outcome: diagnostics.OutcomeBlocked, DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationNotApplicable, Cause: &diagnostics.Cause{Category: diagnostics.CategoryPolicy, Code: "access_unavailable"}}
				native = &blocked
			}
			result.Diagnostic = native
			return result, err
		})
	}
	tool.Execute = func(ctx context.Context, fence conversations.Fence, input json.RawMessage) (string, error) {
		result, err := tool.ExecuteResult(ctx, fence, input)
		return result.Text, err
	}
	return tool
}
