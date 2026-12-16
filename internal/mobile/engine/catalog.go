package engine

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/interact"
)

// Catalog resolves current owner-scoped tools. It must not read credentials into
// the model context. The engine pins definitions/policies at admission and checks
// the live binding again before dispatch; newly enabled tools need a new turn.
type Catalog func(context.Context, string) ([]Tool, error)

// CatalogFactory binds a live catalog to one fenced execution repository.
type CatalogFactory func(*Engine) Catalog

func copyTool(t Tool) (Tool, error) {
	if t.Definition.Name == "" || t.Revision == "" || t.Execute == nil || (t.Effect != "read" && t.Effect != "mutating" && t.Effect != "unknown") {
		return Tool{}, errors.New("invalid native tool binding")
	}
	if _, single := t.Actions[""]; single && len(t.Actions) != 1 {
		return Tool{}, errors.New("mixed default and named action policy")
	}
	actions := map[string]skill.ActionPolicy{}
	for name, a := range t.Actions {
		if len(name) > 128 || (a.Effect != "read" && a.Effect != "mutating" && a.Effect != "unknown") {
			return Tool{}, errors.New("invalid native action policy")
		}
		a.Scopes = append([]string(nil), a.Scopes...)
		actions[name] = a
	}
	t.Actions = actions
	t.RequiredScopes = append([]string(nil), t.RequiredScopes...)
	t.Definition.InputSchema = append([]byte(nil), t.Definition.InputSchema...)
	return t, nil
}

type operationKey struct{}

// OperationID is the semantic operation identity assigned by the fenced engine,
// never an argument supplied by the model. Local atomic adapters journal their
// result in the same transaction as their effect.
func OperationID(ctx context.Context) string {
	id, ok := ctx.Value(operationKey{}).(string)
	if !ok {
		return ""
	}
	return id
}

func (e *Engine) executeTool(ctx context.Context, f conversations.Fence, t Tool, id string, input json.RawMessage, approval bool) (string, error) {
	result, err := e.executeToolResult(ctx, f, t, id, input, approval)
	return result.Text, err
}

func (e *Engine) executeToolResult(ctx context.Context, f conversations.Fence, t Tool, id string, input json.RawMessage, approval bool) (invocation skill.Result, resultErr error) {
	started := time.Now().UTC()
	defer func() {
		if invocation.Observation != nil {
			return
		}
		native := diagnostics.DefaultResult(resultErr)
		if invocation.Diagnostic != nil {
			native = diagnostics.Normalize(*invocation.Diagnostic)
		}
		callCtx, observation := diagnostics.BeginAt(ctx, diagnostics.FamilyForTool(t.Definition.Name), "invoke", started)
		finished := diagnostics.End(callCtx, observation, native)
		invocation.Diagnostic, invocation.Observation = &native, &finished
	}()
	if approval {
		// Keep the approving session live during external I/O as well. A
		// revoked approval cancels the request; its effect may already exist,
		// so the normal ambiguous-outcome journal still forbids replay.
		guarded, cancel := e.Repo.TurnContext(ctx, f)
		defer cancel()
		ctx = guarded
	}
	bridge := turnInteraction{e: e, f: f, a: AuthorityFrom(ctx)}
	if e.Browser && (t.RequiresFullAccess || t.InternalConfirmations && interact.FullAccess(ctx, f.OwnerID)) {
		bridge.autoDecisions = &sync.Map{}
	}
	ctx = interact.WithPrompter(ctx, bridge)
	ctx = interact.WithConfirmer(ctx, bridge)
	ctx = context.WithValue(ctx, operationKey{}, id)
	if t.ExecuteResult != nil {
		return t.ExecuteResult(ctx, f, input)
	}
	text, err := t.Execute(ctx, f, input)
	return skill.Result{Text: text, Diagnostic: normalizeToolResult(ctx, t, input, text, err)}, err
}

func normalizeToolResult(ctx context.Context, tool Tool, input json.RawMessage, text string, err error) *diagnostics.Result {
	if tool.NormalizeResult != nil {
		if native := tool.NormalizeResult(ctx, input, text, err); native != nil {
			cloned := diagnostics.Normalize(*native)
			return &cloned
		}
	}
	return nil
}

func cloneInvocation(result skill.Result) skill.Result {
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

func negativeToolOutcome(result *diagnostics.Result) bool {
	if result == nil || result.Validate() != nil {
		return false
	}
	switch result.Outcome {
	case diagnostics.OutcomeFailed, diagnostics.OutcomeBlocked, diagnostics.OutcomeCancelled, diagnostics.OutcomeUnknown, diagnostics.OutcomePartial:
		return true
	}
	return false
}

func requiredToolOutcome(tool Tool, input json.RawMessage, text string, result *diagnostics.Result) bool {
	if negativeToolOutcome(result) || (result != nil && result.Outcome == diagnostics.OutcomePending) {
		return false
	}
	if !tool.StrictDiagnosticProof {
		return successfulOutcome(text) // Legacy invocation compatibility only.
	}
	if result == nil {
		return false
	}
	proof := diagnostics.VerifyAcceptancePredicate
	if tool.RequiredDiagnosticProof != nil {
		proof = tool.RequiredDiagnosticProof(input)
	}
	return result.Confirmed(proof)
}

func unverifiedRequiredResult(result *diagnostics.Result) string {
	cloned := diagnostics.DefaultResult(nil)
	if result != nil {
		cloned = diagnostics.Normalize(*result)
	}
	cloned.Outcome, cloned.Verification = diagnostics.OutcomeUnverified, diagnostics.VerificationUnverified
	return diagnostics.RenderResult(cloned, "ru")
}

func (e *Engine) toolsFor(ctx context.Context, owner string) (map[string]Tool, error) {
	out := make(map[string]Tool, len(e.tools))
	for name := range e.tools {
		out[name] = e.tools[name]
	}
	if e.Catalog == nil {
		return out, nil
	}
	extra, err := e.Catalog(ctx, owner)
	if err != nil {
		return nil, err
	}

	for i := range extra {
		t := extra[i]
		t, err = copyTool(t)
		if err != nil {
			return nil, err
		}
		if _, exists := out[t.Definition.Name]; exists {
			return nil, errors.New("duplicate native catalog binding")
		}
		out[t.Definition.Name] = t
	}

	return out, nil
}

func hasScopes(a Authority, required []string) bool {
	for _, r := range required {
		found := false
		for _, s := range a.Scopes {
			if r == s {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func actionPolicy(a Authority, t Tool, input json.RawMessage) (skill.ActionPolicy, bool) {
	if len(t.Actions) == 0 {
		return skill.ActionPolicy{Effect: t.Effect}, true
	}
	name := ""
	if _, single := t.Actions[""]; !single {
		var v map[string]json.RawMessage
		field := t.ActionField
		if field == "" {
			field = "action"
		}
		if json.Unmarshal(input, &v) != nil || json.Unmarshal(v[field], &name) != nil {
			return skill.ActionPolicy{}, false
		}
	}
	p, ok := t.Actions[name]
	return p, ok && hasScopes(a, p.Scopes)
}

// Capabilities returns the tools permitted for this caller and conversation,
// using the exact same filtering as admission. No account IDs/tokens or prompts.
func (e *Engine) Capabilities(ctx context.Context, owner string, c conversations.Conversation) ([]Tool, error) {
	if c.OwnerID != owner || owner == "" {
		return nil, conversations.ErrNotFound
	}
	if AuthorityFrom(ctx).PrincipalType == "service" && c.Settings.MemoryMode != "isolated" {
		return nil, conversations.ErrInvalid
	}
	tools, err := e.toolsFor(ctx, owner)
	if err != nil {
		return nil, err
	}
	var out []Tool
	for name := range tools {
		t := tools[name]
		if t.RequiresFullAccess && (!e.Browser || !c.FullAccess || !workspacePrincipal(AuthorityFrom(ctx), owner)) {
			continue
		}
		if permits(AuthorityFrom(ctx), t) && (c.Settings.MemoryMode != "isolated" || t.Isolated) {
			out = append(out, t)
		}
	}
	return out, nil
}

func successfulOutcome(result string) bool {
	var v struct {
		Status string `json:"status"`
	}
	if json.Unmarshal([]byte(result), &v) == nil {
		switch v.Status {
		case "lookup_failed", "invalid_input", "rejected", "unavailable":
			return false
		}
	}
	return true
}

// prepareWebSynthesis rechecks every web binding against the accepted turn.
// A tool name, cached string or another adapter's result cannot opt into this path.
func (e *Engine) prepareWebSynthesis(ctx context.Context, f conversations.Fence, p policy, req *llm.Request) (string, bool) {
	live, err := e.toolsFor(ctx, f.OwnerID)
	if err != nil {
		return "", false
	}
	for _, ex := range req.ToolExchanges {
		for _, call := range ex.ToolCalls {
			t, ok := live[call.Name]
			if !ok || (call.Name != "webfetch" && call.Name != "websearch") || t.PrepareWebSynthesis == nil ||
				!t.StrictDiagnosticProof || !t.Isolated || t.Effect != "read" || t.RequiresFullAccess ||
				!permits(p.Authority, t) || toolDigest(t) != p.Tools[call.Name] {
				return "", false
			}
		}
	}
	if prepare := live["webfetch"].PrepareWebSynthesis; prepare != nil {
		return prepare(req)
	}
	return "", false
}
