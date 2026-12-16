package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"time"

	"go.uber.org/zap"

	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/eventbus"
	"github.com/iulita-ai/iulita/internal/i18n"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/skill"
)

// maxSpecSystemPrompt bounds the per-agent custom system prompt (in runes) to
// keep a runaway parent-generated instruction from blowing up the context.
const maxSpecSystemPrompt = 4000

// Runner executes a single sub-agent task with a simplified agentic loop.
// Unlike the main assistant, it has no storage, no history, no compression,
// no approvals, and no streaming. It runs in a fresh context with only
// the tools assigned to the agent type.
type Runner struct {
	executionGuard func(context.Context) error
	diagnostics    *diagnostics.Service
	provider       llm.Provider
	registry       *skill.Registry
	notifier       channel.StatusNotifier
	bus            *eventbus.Bus
	chatID         string
	userID         string
	logger         *zap.Logger
	allowedTools   map[string]bool // runtime allowlist — only these tools can be executed
}

// NewRunner constructs a Runner.
func NewRunner(
	provider llm.Provider,
	registry *skill.Registry,
	notifier channel.StatusNotifier,
	bus *eventbus.Bus,
	chatID string,
	logger *zap.Logger,
) *Runner {
	return &Runner{
		provider: provider,
		registry: registry,
		notifier: notifier,
		bus:      bus,
		chatID:   chatID,
		logger:   logger,
	}
}

// SetUserID sets the user ID for usage tracking events.
func (r *Runner) SetUserID(userID string) {
	r.userID = userID
}

// SetDiagnostics attaches passive diagnostics for standalone runner entrypoints.
// Nested runners inherit the authenticated scope and root trace from context.
func (r *Runner) SetDiagnostics(service *diagnostics.Service) { r.diagnostics = service }

// SetExecutionGuard attaches live authorization for a scheduled run. Set it
// before Run; each runner owns its callback and does not mutate other runners.
func (r *Runner) SetExecutionGuard(guard func(context.Context) error) { r.executionGuard = guard }
func (r *Runner) checkExecution(ctx context.Context) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if r.executionGuard != nil {
		return r.executionGuard(ctx)
	}
	return nil
}

// Run executes the sub-agent and returns a result.
// sharedTokens is a shared atomic counter decremented by each sub-agent's token usage.
// A nil sharedTokens pointer means no shared budget is tracked.
func (r *Runner) Run(ctx context.Context, spec AgentSpec, budget Budget, sharedTokens *atomic.Int64) (result AgentResult) {
	start := time.Now()
	if r.diagnostics != nil {
		ctx = diagnostics.WithService(ctx, r.diagnostics)
	}
	trace := diagnostics.TraceFrom(ctx)
	trace.Source = "subagent"
	ctx = diagnostics.WithTrace(ctx, trace)
	ctx, observation := diagnostics.Begin(ctx, diagnostics.FamilyAgent, "run")
	defer func() { diagnostics.End(ctx, observation, diagnostics.DefaultResult(result.Err)) }()

	// Ensure a per-turn taint holder exists so the search→post interlock works on
	// entry points that bypass the conversation loop (e.g. agent jobs). Idempotent:
	// orchestrate sub-agents inherit the parent's holder and keep sharing it.
	if !skill.HasTurnTaint(ctx) {
		ctx = skill.WithTurnTaint(ctx)
	}
	result = AgentResult{
		ID:   spec.ID,
		Type: spec.Type,
	}

	profiles := Profiles()
	profile, ok := profiles[spec.Type]
	if !ok {
		profile = profiles[AgentTypeGeneric]
	}

	// Build tool definitions from the registry, filtered by the agent's allowlist.
	// Also populates r.allowedTools for runtime enforcement in executeTool.
	tools := r.buildTools(spec, profile)

	// Resolve route hint: spec override → profile default → empty (use default provider).
	routeHint := spec.RouteHint
	if routeHint == "" {
		routeHint = profile.RouteHint
	}

	// Build dynamic system prompt with current time (if available from parent context).
	// Kept dynamic (not in the cached StaticSystemPrompt) so per-agent custom
	// instructions don't fragment the prompt cache shared by same-type agents.
	var dynamicPrompt string
	if currentTime := CurrentTimeFrom(ctx); currentTime != "" {
		dynamicPrompt = "## Current Time (IMPORTANT)\n" + currentTime +
			"\nYou MUST use this exact date and time as the ground truth. NEVER guess or infer the current date."
	}
	if custom := clampRunes(spec.SystemPrompt, maxSpecSystemPrompt); custom != "" {
		if len(custom) < len(spec.SystemPrompt) {
			r.logger.Warn("sub-agent custom system prompt truncated",
				zap.String("agent_id", spec.ID),
				zap.Int("limit_runes", maxSpecSystemPrompt))
		}
		r.logger.Debug("sub-agent using custom system prompt",
			zap.String("agent_id", spec.ID),
			zap.Int("prompt_runes", len([]rune(custom))))
		if dynamicPrompt != "" {
			dynamicPrompt += "\n\n"
		}
		dynamicPrompt += "## Task-specific instructions\n" + custom
	}

	req := llm.Request{
		StaticSystemPrompt: profile.SystemPrompt,
		SystemPrompt:       dynamicPrompt,
		Message:            spec.Task,
		Tools:              tools,
		RouteHint:          routeHint,
		ProfileID:          spec.ProfileID,
		Role:               spec.Role,
		ChatID:             r.chatID, UserID: r.userID, Operation: "agent",
	}
	if p, ok := r.provider.(llm.ProfileInvoker); ok {
		req.RoutingSnapshot = p.AcquireProfileSnapshot()
	}
	if req.RoutingSnapshot != nil && req.Role == "" && spec.RouteHint == "" && spec.Type == AgentTypePlanner {
		req.Role = "complex"
	}

	maxTurns := budget.EffectiveMaxTurns()
	var lastResp llm.Response
	var readNotice string
	locale := i18n.LocaleFrom(ctx).String()
	executionStopped := false

turnLoop:
	for turn := 0; turn < maxTurns; turn++ {
		// Re-read live authorization as well as cooperative cancellation.
		if err := r.checkExecution(ctx); err != nil {
			result.Err = err
			executionStopped = true
			break
		}

		// Soft budget check: if the shared budget is already depleted, stop early.
		// This is a best-effort check — multiple agents may pass this check
		// concurrently before any deducts tokens, causing the budget to be
		// overrun by up to (N_agents - 1) × tokens_per_call. This is by design:
		// a hard reservation pattern would add mutex contention without meaningful
		// benefit given the typical 3-5 agent parallelism level.
		if sharedTokens != nil && sharedTokens.Load() <= 0 {
			result.Err = ErrBudgetExhausted
			break
		}

		var err error
		callCtx, callObservation := diagnostics.Begin(ctx, diagnostics.FamilyLLM, "completion")
		lastResp, err = r.provider.Complete(callCtx, req)
		diagnostics.End(callCtx, callObservation, llm.DiagnosticResult(err))
		if guardErr := r.checkExecution(ctx); guardErr != nil {
			result.Err = guardErr
			executionStopped = true
			break
		}
		if err != nil {
			result.Err = fmt.Errorf("LLM call failed (turn %d)", turn)
			break
		}

		// Track token usage.
		turnTokens := lastResp.Usage.TotalInputTokens() + lastResp.Usage.OutputTokens
		result.Tokens += turnTokens

		r.logger.Info("sub-agent LLM usage",
			zap.String("agent_id", spec.ID),
			zap.String("model", lastResp.Model),
			zap.String("provider", lastResp.Provider),
			zap.String("route_hint", routeHint),
			zap.Int64("input_tokens", lastResp.Usage.InputTokens),
			zap.Int64("output_tokens", lastResp.Usage.OutputTokens),
			zap.Int("turn", turn),
		)

		// Publish usage event so sub-agent tokens are tracked in usage_stats.
		if r.bus != nil && !lastResp.UsageObserved {
			r.bus.Publish(ctx, eventbus.Event{
				Type: eventbus.LLMUsage,
				Payload: eventbus.LLMUsagePayload{
					ChatID:                   r.chatID,
					UserID:                   r.userID,
					Model:                    lastResp.Model,
					Provider:                 lastResp.Provider,
					InputTokens:              lastResp.Usage.InputTokens,
					OutputTokens:             lastResp.Usage.OutputTokens,
					CacheReadInputTokens:     lastResp.Usage.CacheReadInputTokens,
					CacheCreationInputTokens: lastResp.Usage.CacheCreationInputTokens,
					Iteration:                turn,
				},
			})
		}
		result.Turns = turn + 1
		if lastResp.ProfileID != "" {
			req.ProfileID = lastResp.ProfileID
			req.Role = lastResp.Role
		}

		// Deduct from shared budget.
		if sharedTokens != nil {
			if sharedTokens.Add(-turnTokens) <= 0 {
				// Never release an unchecked synthesis after exhausting the budget.
				if readNotice == "" {
					result.Output = lastResp.Content
				}
				result.Err = ErrBudgetExhausted
				break
			}
		}

		// Emit progress notification.
		r.emitStatus(ctx, EventAgentProgress, map[string]string{
			"agent_id": spec.ID,
			"turn":     fmt.Sprintf("%d", turn+1),
		})

		if readNotice != "" {
			// This is the single text-only turn. Reject extra calls and keep
			// the original safe failure if the model gave no usable answer.
			if text, ok := skill.CompleteReadSynthesis(lastResp, readNotice); ok {
				result.Output, result.Err = text, nil
			}
			break
		}

		// No tool calls — this is the final text response.
		if len(lastResp.ToolCalls) == 0 {
			result.Output = lastResp.Content
			break
		}

		// Execute tool calls.
		exchange := llm.ToolExchange{
			AssistantText:    lastResp.Content,
			ToolCalls:        lastResp.ToolCalls,
			ReasoningContent: lastResp.ReasoningContent,
			ProfileID:        lastResp.ProfileID,
		}

		recoveringRead := false
		for index, tc := range lastResp.ToolCalls {
			if recoveringRead {
				// An identical sibling is a retry, not an independent source.
				if tc.ID == "" || !skill.IsSynthesisRead(r.registry, tc) || slices.ContainsFunc(lastResp.ToolCalls[:index], func(prev llm.ToolCall) bool {
					return prev.ID == tc.ID || prev.Name == tc.Name && bytes.Equal(prev.Input, tc.Input)
				}) {
					break turnLoop
				}
			}
			toolResult, guardErr := r.executeToolChecked(ctx, tc)
			if guardErr != nil {
				result.Err = guardErr
				executionStopped = true
				break turnLoop
			}
			exchange.Results = append(exchange.Results, toolResult)
			if service := diagnostics.ServiceFrom(ctx); service != nil && service.ExplainEnabled() && toolResult.Diagnostic != nil {
				switch toolResult.Diagnostic.Outcome {
				case diagnostics.OutcomeFailed, diagnostics.OutcomeUnknown, diagnostics.OutcomePartial, diagnostics.OutcomeCancelled:
					// A failed/ambiguous native action is evidence, not an invitation
					// to repeat a mutation in the next model round.
					result.Output = diagnostics.RenderResult(*toolResult.Diagnostic, locale)
					result.Err = errors.New("tool operation did not complete successfully")
					if turn+1 < maxTurns && !skill.RemoteOutputUsedInTurn(ctx) && skill.ReadFailure(r.registry, tc, toolResult) {
						recoveringRead = true
						continue
					}
					break turnLoop
				}
			}
			if recoveringRead && (toolResult.IsError || toolResult.Diagnostic == nil || !toolResult.Diagnostic.Confirmed(diagnostics.VerifyResourceReadback)) {
				break turnLoop
			}
		}

		req.ToolExchanges = append(req.ToolExchanges, exchange)
		if recoveringRead {
			var ok bool
			readNotice, ok = skill.PrepareReadSynthesis(r.registry, &req, locale)
			if !ok {
				break
			}
		}
	}

	if executionStopped {
		result.Output = ""
		result.Duration = time.Since(start)
		return result
	}
	// A provider/skill may ignore cancellation. Never return its late text or
	// tool output after revocation, even via the exhausted-turn fallback.
	if err := r.checkExecution(ctx); err != nil {
		result.Err = err
		result.Output = ""
		result.Duration = time.Since(start)
		return result
	}
	// If we exhausted turns without a final text response, use whatever we have.
	if result.Output == "" && lastResp.Content != "" && readNotice == "" {
		result.Output = lastResp.Content
	}

	result.Duration = time.Since(start)
	return result
}

// buildTools constructs the tool definitions available to this agent.
func (r *Runner) buildTools(spec AgentSpec, profile AgentTypeProfile) []llm.ToolDefinition {
	// Determine the allowlist.
	allowlist := spec.Tools
	if len(allowlist) == 0 {
		allowlist = profile.DefaultTools
	}

	// Build a lookup set if we have an allowlist.
	var allowed map[string]bool
	if len(allowlist) > 0 {
		allowed = make(map[string]bool, len(allowlist))
		for _, name := range allowlist {
			allowed[name] = true
		}
	}

	r.allowedTools = make(map[string]bool)

	var tools []llm.ToolDefinition
	for _, s := range r.registry.EnabledSkills() {
		if scope, ok := s.(skill.MainLoopOnly); ok && scope.MainLoopOnly() {
			continue
		}
		schema := s.InputSchema()
		if schema == nil {
			continue // text-only skills don't become tools
		}

		// Never allow the orchestrate tool in sub-agents (belt-and-suspenders alongside depth check).
		if s.Name() == "orchestrate" {
			continue
		}

		// Skip skills that require approval (e.g., shell_exec with ApprovalManual).
		// Sub-agents bypass the approval flow, so they must not have access to
		// approval-gated skills in the first place.
		if ad, ok := s.(skill.ApprovalDeclarer); ok && ad.ApprovalLevel() > skill.ApprovalAuto {
			continue
		}

		// Apply allowlist filter.
		if allowed != nil && !allowed[s.Name()] {
			continue
		}

		r.allowedTools[s.Name()] = true
		tools = append(tools, llm.ToolDefinition{
			Name:        s.Name(),
			Description: s.Description(),
			InputSchema: schema,
		})
	}

	return tools
}

// executeTool runs a single tool call via the skill registry.
// Sub-agents skip approval checks — they run in trusted context.
// Runtime enforcement: only tools in r.allowedTools (set by buildTools) can be executed.
func (r *Runner) executeTool(ctx context.Context, tc llm.ToolCall) llm.ToolResult {
	result, executionErr := r.executeToolChecked(ctx, tc)
	if executionErr != nil {
		result.IsError = true
		result.Content = "error: execution no longer authorized"
	}
	return result
}
func (r *Runner) executeToolChecked(ctx context.Context, tc llm.ToolCall) (wireResult llm.ToolResult, executionErr error) {
	var invocation *skill.Result
	defer func() {
		if invocation != nil {
			wireResult.Diagnostic, wireResult.Observation = invocation.Diagnostic, invocation.Observation
			wireResult.Verbatim, wireResult.ModelOutputRevalidate = invocation.Verbatim, invocation.ModelOutputRevalidate
			return
		}
		native := diagnostics.Result{Outcome: diagnostics.OutcomeBlocked, DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationNotApplicable, Cause: &diagnostics.Cause{Category: diagnostics.CategoryPolicy, Code: "access_unavailable"}}
		callCtx, observation := diagnostics.Begin(ctx, diagnostics.FamilyForTool(tc.Name), "admission")
		finished := diagnostics.End(callCtx, observation, native)
		wireResult.Diagnostic, wireResult.Observation = &native, &finished
	}()
	denied := func(err error) (llm.ToolResult, error) {
		return llm.ToolResult{ToolCallID: tc.ID, IsError: true, Content: "error: execution no longer authorized"}, err
	}
	if err := r.checkExecution(ctx); err != nil {
		return denied(err)
	}
	// Runtime allowlist enforcement — defense in depth against hallucinated tool calls.
	if !r.allowedTools[tc.Name] {
		r.logger.Warn("sub-agent: tool call blocked by allowlist",
			zap.String("skill", tc.Name))
		return llm.ToolResult{
			ToolCallID: tc.ID,
			Content:    fmt.Sprintf("error: tool %q is not available to this agent", tc.Name),
			IsError:    true,
		}, nil
	}

	s, ok := r.registry.Get(tc.Name)
	if !ok {
		r.logger.Warn("sub-agent: unknown or disabled skill", zap.String("skill", tc.Name))
		return llm.ToolResult{
			ToolCallID: tc.ID,
			Content:    fmt.Sprintf("error: unknown skill %q", tc.Name),
			IsError:    true,
		}, nil
	}

	if readOnlyTools(ctx) {
		action, reviewed := skill.DiagnosticActionFor(tc.Name, tc.Input)
		if !r.registry.IsBuiltin(tc.Name) || !reviewed || action.Effect != diagnostics.EffectNone {
			return llm.ToolResult{ToolCallID: tc.ID, Content: "error: unattended jobs permit only reviewed read actions", IsError: true}, nil
		}
	}
	if scope, ok := s.(skill.MainLoopOnly); ok && scope.MainLoopOnly() {
		return llm.ToolResult{ToolCallID: tc.ID, Content: "error: tool is only available in the main conversation", IsError: true}, nil
	}
	start := time.Now()
	caller := skill.RemoteCallerFrom(ctx)
	if caller == "" {
		caller = "delegate"
	}
	ctx = skill.WithRemoteCaller(skill.WithUserID(ctx, r.userID), caller)
	if err := r.checkExecution(ctx); err != nil {
		return denied(err)
	}
	result, err := skill.Invoke(ctx, s, tc.Input)
	invocation = &result
	output := result.Text
	if guardErr := r.checkExecution(ctx); guardErr != nil {
		return denied(guardErr)
	}
	durationMs := time.Since(start).Milliseconds()

	if r.bus != nil {
		r.bus.Publish(ctx, eventbus.Event{
			Type: eventbus.SkillExecuted,
			Payload: eventbus.SkillExecutedPayload{
				ChatID:     r.chatID,
				UserID:     r.userID,
				SkillName:  tc.Name,
				ToolCallID: tc.ID,
				Success:    err == nil,
				DurationMs: durationMs,
				Iteration:  -1,
				Origin:     domain.SkillOriginSubagent,
			},
		})
	}

	if err != nil {
		r.logger.Error("sub-agent: skill execution failed",
			zap.String("skill", tc.Name))
		return llm.ToolResult{
			ToolCallID: tc.ID,
			Content:    "error: tool operation failed",
			IsError:    true,
		}, nil
	}

	return llm.ToolResult{
		ToolCallID: tc.ID,
		Content:    output,
	}, nil
}

// clampRunes truncates s to at most max runes (rune-safe, never splits a
// multi-byte character). Returns s unchanged when it already fits.
func clampRunes(s string, limit int) string {
	if len(s) <= limit { // fast path: byte len <= limit ⇒ rune count <= limit
		return s
	}
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit])
}

// emitStatus sends a status event if a notifier is available.
func (r *Runner) emitStatus(ctx context.Context, eventType string, data map[string]string) {
	if r.notifier == nil {
		return
	}
	_ = r.notifier.NotifyStatus(ctx, r.chatID, channel.StatusEvent{ //nolint:errcheck // status notifications are best-effort
		Type: eventType,
		Data: data,
	})
}
