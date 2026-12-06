package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/i18n"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/interact"
	"golang.org/x/text/language"
)

// SetDiagnostics attaches passive observation before message processing starts.
// It grants no additional skill, account, channel or model authority.
func (a *Assistant) SetDiagnostics(service *diagnostics.Service) { a.diagnostics = service }

func (a *Assistant) explainDiagnostics() bool {
	return a.diagnostics != nil && a.diagnostics.ExplainEnabled()
}

func finishQueueObservation(ctx context.Context, observation diagnostics.Observation, err error) {
	result := diagnostics.DefaultResult(err)
	result.DispatchState, result.EffectKind, result.EffectState = diagnostics.NotDispatched, diagnostics.EffectNone, diagnostics.EffectStateNone
	if err == nil {
		result = diagnostics.Success(diagnostics.VerifyAcceptancePredicate, "conversation-lock-acquired-v1", time.Now().UTC())
		result.DispatchState = diagnostics.NotDispatched
	} else if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		result.Outcome = diagnostics.OutcomeBlocked
		result.Cause = &diagnostics.Cause{Category: diagnostics.CategoryPolicy, Code: "access_unavailable"}
	}
	diagnostics.End(context.WithoutCancel(ctx), observation, result)
}

func storageDiagnosticResult(err error, written bool) diagnostics.Result {
	result := diagnostics.DefaultResult(err)
	if err != nil {
		return result
	}
	proof := diagnostics.VerifyResourceReadback
	if written {
		proof = diagnostics.VerifyAcceptancePredicate
	}
	result = diagnostics.Success(proof, "conversation-repository-v1", time.Now().UTC())
	result.DispatchState = diagnostics.NotDispatched
	if written {
		result.DispatchState, result.EffectKind, result.EffectState = diagnostics.Dispatched, diagnostics.EffectLocalWrite, diagnostics.EffectConfirmed
	}
	return result
}

func diagnosticFailure(result *diagnostics.Result) bool {
	if result == nil || result.Validate() != nil {
		return false
	}
	switch result.Outcome {
	case diagnostics.OutcomeFailed, diagnostics.OutcomeBlocked, diagnostics.OutcomeCancelled, diagnostics.OutcomeUnknown, diagnostics.OutcomePartial:
		return true
	}
	return false
}

// This predicate proves the required invocation only. A legacy unverified
// result never becomes proof of a business write; reviewed negative outcomes
// cannot satisfy even the old invocation-success guard.
func toolInvocationSatisfied(result llm.ToolResult) bool {
	if result.IsError || result.PendingApproval || diagnosticFailure(result.Diagnostic) {
		return false
	}
	return result.Diagnostic == nil || result.Diagnostic.Outcome != diagnostics.OutcomePending
}

func (a *Assistant) requiredToolSatisfied(name string, input json.RawMessage, result llm.ToolResult) bool {
	if !toolInvocationSatisfied(result) {
		return false
	}
	if !a.explainDiagnostics() {
		return true // Existing technical-invocation compatibility, never native proof.
	}
	if result.Diagnostic == nil {
		return false
	}
	proof := diagnostics.VerifyAcceptancePredicate
	if original, ok := a.registry.Get(name); ok {
		if declared, ok := original.(skill.DiagnosticProofDeclarer); ok {
			proof = declared.RequiredDiagnosticProof(input)
		}
	}
	return result.Diagnostic.Confirmed(proof)
}

// failedWebSearch accepts the reviewed builtin's failure only. A raw tool
// error or a model-supplied error string cannot trigger this response.
func (a *Assistant) failedWebSearch(name string, result llm.ToolResult) bool {
	native := result.Diagnostic
	return name == "websearch" && a.registry.IsBuiltin(name) && !result.PendingApproval &&
		native != nil && native.Outcome == diagnostics.OutcomeFailed && native.Cause != nil &&
		native.Cause.Code == diagnostics.CodeWebSearchFailed && native.Validate() == nil
}

type webSearchRussianFallback struct{}

// A photo or file may carry no caption. Reuse the already loaded history of
// this conversation without giving an attachment, quotation or another actor a vote.
func withWebSearchMediaLocale(ctx context.Context, msg channel.IncomingMessage, current *domain.ChatMessage, history []domain.ChatMessage) context.Context {
	if msg.ChannelType != "telegram" || i18n.TagString(i18n.LocaleFrom(ctx)) != "en" {
		return ctx
	}
	if _, hasText := searchProseLanguage(msg.Text); hasText {
		return ctx
	}
	if i18n.ResolveLocale("", msg.LanguageCode) == language.Russian {
		return context.WithValue(ctx, webSearchRussianFallback{}, true)
	}
	if current.UserID == "" {
		return ctx
	}
	for i := len(history) - 1; i >= 0; i-- {
		item := history[i]
		if item.ID >= current.ID || item.ChatID != current.ChatID || item.UserID != current.UserID || item.Role != domain.RoleUser {
			continue
		}
		hint, hasText := searchProseLanguage(item.Content)
		if hasText {
			if hint == language.Russian {
				return context.WithValue(ctx, webSearchRussianFallback{}, true)
			}
			break
		}
	}
	return ctx
}

func searchProseLanguage(text string) (language.Tag, bool) {
	// Stored rows can start with the quote marker after TrimSpace. Include a
	// newline so sshIntentText recognizes it at the very start of the row too.
	text = text[:min(len(text), 4096)]
	text, _, _ = strings.Cut(text, "[document: ")
	text = strings.ReplaceAll(text, "[image]", "")
	return replyProseLanguage("\n" + text)
}

func diagnosticExplanation(ctx context.Context, result *diagnostics.Result) string {
	if result == nil {
		fallback := diagnostics.DefaultResult(nil)
		result = &fallback
	}
	locale := i18n.TagString(i18n.LocaleFrom(ctx))
	if locale == "en" && result.Cause != nil && result.Cause.Code == diagnostics.CodeWebSearchFailed {
		historyRussian := ctx.Value(webSearchRussianFallback{}) != nil
		if actor, ok := interact.TurnActorFrom(ctx); ok && actor.Channel == "telegram" && (historyRussian || turnReplyLocale(ctx) == language.Russian) {
			locale = "ru"
		}
	}
	return diagnostics.RenderResult(*result, locale)
}

func requiredDiagnosticExplanation(ctx context.Context, result *diagnostics.Result) string {
	if result != nil && result.Outcome == diagnostics.OutcomeSucceeded {
		cloned := diagnostics.Normalize(*result)
		cloned.Outcome, cloned.Verification = diagnostics.OutcomeUnverified, diagnostics.VerificationUnverified
		return diagnosticExplanation(ctx, &cloned)
	}
	return diagnosticExplanation(ctx, result)
}

func attachAdmissionDiagnostic(ctx context.Context, name string, result *llm.ToolResult) {
	outcome := diagnostics.OutcomeBlocked
	if result.PendingApproval {
		outcome = diagnostics.OutcomePending
	}
	native := diagnostics.Result{Outcome: outcome, DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationNotApplicable}
	if result.IsError {
		native.Cause = &diagnostics.Cause{Category: diagnostics.CategoryPolicy, Code: "access_unavailable"}
	}
	if result.PendingApproval {
		native.Cause = &diagnostics.Cause{Category: diagnostics.CategoryConfirmation, Code: "confirmation_required"}
	}
	callCtx, observation := diagnostics.Begin(ctx, diagnostics.FamilyForTool(name), "admission")
	finished := diagnostics.End(callCtx, observation, native)
	result.Diagnostic, result.Observation = &native, &finished
}

// Model errors are classified only by trusted error interfaces and sentinels.
// Messages, payloads, endpoints and raw provider codes are never retained.
func modelDiagnosticResult(err error) diagnostics.Result {
	return llm.DiagnosticResult(err)
}

func diagnosticCauseCode(result diagnostics.Result) string {
	if result.Cause != nil {
		return result.Cause.Code
	}
	return "unknown_error"
}

func synthesisFailureExplanation(ctx context.Context, exchanges []llm.ToolExchange, failure diagnostics.Result) string {
	var parts []string
	seen := map[string]bool{}
	finalText := diagnosticExplanation(ctx, &failure)
	if failure.NativeRef != nil && failure.NativeRef.Kind == "ssh" && (failure.Outcome == diagnostics.OutcomeUnverified || failure.Outcome == diagnostics.OutcomeFailed) {
		if _, known := sshExitCode(&failure); known {
			finalText = sshSynthesisFallback(ctx, sshFailureToolResult(exchanges, failure), "unavailable")
		}
	}
	for _, exchange := range exchanges {
		for _, result := range exchange.Results {
			if result.Diagnostic == nil || result.Diagnostic.Validate() != nil || result.Diagnostic.Outcome == diagnostics.OutcomeUnverified {
				continue
			}
			if failure.NativeRef != nil && failure.NativeRef.Kind == "ssh" && result.Diagnostic.NativeRef != nil && *result.Diagnostic.NativeRef == *failure.NativeRef && result.Diagnostic.Outcome == failure.Outcome {
				continue // The exact final SSH execution is rendered with its bound native envelope above.
			}
			// A successful local metadata read is not the operation being
			// explained. Its no-dispatch status must never describe a later
			// command that actually ran. Preserve prior write/remote effects.
			if native := result.Diagnostic; native.Outcome == diagnostics.OutcomeSucceeded && native.DispatchState == diagnostics.NotDispatched && native.EffectKind == diagnostics.EffectNone && native.EffectState == diagnostics.EffectStateNone {
				continue
			}
			text := diagnosticExplanation(ctx, result.Diagnostic)
			if text != finalText && !seen[text] && len(parts) < 4 {
				parts = append(parts, text)
				seen[text] = true
			}
		}
	}
	parts = append(parts, finalText)
	return strings.Join(parts, "\n")
}

func sshFailureToolResult(exchanges []llm.ToolExchange, failure diagnostics.Result) llm.ToolResult {
	for i := len(exchanges) - 1; i >= 0; i-- {
		for _, call := range exchanges[i].ToolCalls {
			if call.Name != "remote_exec" && call.Name != "remote_chain" {
				continue
			}
			for j := len(exchanges[i].Results) - 1; j >= 0; j-- {
				result := exchanges[i].Results[j]
				if result.ToolCallID == call.ID && result.Diagnostic != nil && result.Diagnostic.NativeRef != nil && failure.NativeRef != nil && *result.Diagnostic.NativeRef == *failure.NativeRef {
					result.Diagnostic = &failure
					return result
				}
			}
		}
	}
	return llm.ToolResult{Diagnostic: &failure}
}

func cloneToolResult(result llm.ToolResult) llm.ToolResult {
	if result.Diagnostic != nil {
		cloned := diagnostics.Normalize(*result.Diagnostic)
		result.Diagnostic = &cloned
	}
	if result.Observation != nil {
		cloned := *result.Observation
		cloned.Result = diagnostics.Normalize(cloned.Result)
		result.Observation = &cloned
	}
	return result
}

// readOptionalDiagnostic retains existing optional-context fallback while observing native storage failures.
func readOptionalDiagnostic[T any](ctx context.Context, action string, read func(context.Context) (T, error)) T {
	callCtx, observation := diagnostics.Begin(ctx, diagnostics.FamilyStorage, action)
	value, err := read(callCtx)
	diagnostics.End(callCtx, observation, storageDiagnosticResult(err, false))
	return value
}
