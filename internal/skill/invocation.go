package skill

import (
	"context"
	"encoding/json"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

// Invoke executes the original registered object exactly once. It deliberately
// does not wrap or replace it, so optional authority and delivery interfaces keep
// their existing meaning. Dispatchers retain all admission checks.
func Invoke(ctx context.Context, s Skill, input json.RawMessage) (Result, error) {
	return InvokeFunc(ctx, s, input, func(ctx context.Context) (Result, error) {
		if rich, ok := s.(ResultExecutor); ok {
			return rich.ExecuteResult(ctx, input)
		}
		text, err := s.Execute(ctx, input)
		return Result{Text: text}, err
	})
}

// InvokeFunc observes a reviewed native adapter using the same original skill
// identity, including account-repository paths that must not call legacy Execute.
func InvokeFunc(ctx context.Context, s Skill, input json.RawMessage, execute func(context.Context) (Result, error)) (Result, error) {
	callCtx, observation := diagnostics.Begin(ctx, diagnostics.FamilyForTool(s.Name()), "invoke")
	result, err := execute(callCtx)
	if result.Diagnostic == nil {
		if reporter, ok := s.(DiagnosticReporter); ok {
			result.Diagnostic = reporter.DiagnosticResult(callCtx, input, result.Text, err)
		}
	}
	if result.Diagnostic == nil || result.Diagnostic.Validate() != nil {
		fallback := diagnostics.DefaultResult(err)
		result.Diagnostic = &fallback
	} else {
		native := diagnostics.Normalize(*result.Diagnostic)
		result.Diagnostic = &native
	}
	finished := diagnostics.End(callCtx, observation, *result.Diagnostic)
	result.Observation = &finished
	return result, err
}
