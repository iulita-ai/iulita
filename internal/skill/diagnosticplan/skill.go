// Package diagnosticplan exposes bounded, server-selected diagnostic plans.
package diagnosticplan

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/diagnosticruntime"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/interact"
)

// Planner is the authenticated host boundary; tools cannot install check callbacks.
type Planner interface {
	Propose(context.Context, diagnostics.Scope, diagnosticruntime.Request) (diagnostics.Plan, error)
	Get(context.Context, diagnostics.Scope, string) (diagnostics.Plan, error)
	Execute(context.Context, diagnostics.Scope, string, string, uint64, string) (diagnostics.Plan, error)
	Cancel(context.Context, diagnostics.Scope, string) (diagnostics.Plan, error)
}

// Skill manages one current conversation's reviewed plans.
type Skill struct {
	service *diagnostics.Service
	planner Planner
}

// New constructs the tool; a nil planner keeps it disabled.
func New(service *diagnostics.Service, planner Planner) *Skill {
	return &Skill{service: service, planner: planner}
}

// Name returns the stable host identifier.
func (s *Skill) Name() string { return "diagnostic_plan" }

// Description describes explicit planning and one-shot execution consent.
func (s *Skill) Description() string {
	return "Propose, inspect, execute or cancel a bounded diagnostic plan in this private conversation. Only the server selects reviewed checks and repairs. Execution requires native owner confirmation of the exact plan. Completed checks do not prove the original operation succeeded; never retry an unknown mutation."
}

// InputSchema accepts opaque native targets and intent, never executable steps.
func (s *Skill) InputSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","additionalProperties":false,"required":["action"],"properties":{"action":{"type":"string","enum":["propose","status","execute","cancel"]},"target":{"type":"object","additionalProperties":false,"properties":{"operation_id":{"type":"string","maxLength":256},"resource_kind":{"type":"string","maxLength":32},"resource_ref":{"type":"string","maxLength":256}}},"intent":{"type":"string","enum":["inspect","verify"]},"plan_id":{"type":"string","maxLength":256}}}`)
}

// ApprovalLevel delegates exact approval to the native confirmation boundary.
func (s *Skill) ApprovalLevel() skill.ApprovalLevel { return skill.ApprovalAuto }

// MainLoopOnly excludes delegated and background use.
func (s *Skill) MainLoopOnly() bool { return true }

// TerminalResult prevents model reinterpretation of native outcomes.
func (s *Skill) TerminalResult() bool { return true }

// SkipLedgerDedup leaves idempotence to durable plan controls.
func (s *Skill) SkipLedgerDedup() bool { return true }

// SuppressResultPreview excludes private control state from logs.
func (s *Skill) SuppressResultPreview() bool { return true }

// IsSensitiveOutput restricts output to the authenticated owner.
func (s *Skill) IsSensitiveOutput() bool { return true }

// DefaultEnabled follows the actual active runtime dependency.
func (s *Skill) DefaultEnabled() bool {
	return s.planner != nil && s.service != nil && s.service.ExplainEnabled()
}

// Execute parses a closed request and rechecks scope before every projection.
func (s *Skill) Execute(ctx context.Context, raw json.RawMessage) (text string, executeErr error) {
	ctx, finish := skill.NativeAction(ctx, s.Name(), raw)
	defer func() { finish(executeErr) }()
	scope, ok := diagnostics.ScopeFrom(ctx)
	if !ok || scope.OwnerID != skill.UserIDFrom(ctx) || !s.DefaultEnabled() {
		return "", diagnostics.ErrDisabled
	}
	if skill.RemoteOutputUsedInTurn(ctx) {
		return "", diagnostics.ErrAuthorization
	}
	var in struct {
		Action string                   `json:"action"`
		Target diagnosticruntime.Target `json:"target"`
		Intent string                   `json:"intent"`
		PlanID string                   `json:"plan_id"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > 8192 || decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF {
		return "", diagnostics.ErrInvalid
	}
	var plan diagnostics.Plan
	var err error
	switch in.Action {
	case "propose":
		if in.PlanID != "" {
			return "", diagnostics.ErrInvalid
		}
		if in.Intent == "" {
			in.Intent = "inspect"
		}
		request := diagnosticruntime.Request{Target: in.Target, Intent: in.Intent}
		data, marshalErr := json.Marshal(request)
		if marshalErr != nil {
			return "", marshalErr
		}
		root := diagnostics.TraceFrom(ctx).RootID
		if root == "" {
			root = uuid.NewString()
		}
		request.IdempotencyKey = uuid.NewSHA1(uuid.NameSpaceOID, append([]byte(root), data...)).String()
		plan, err = s.planner.Propose(ctx, scope, request)
	case "status", "execute", "cancel":
		if in.PlanID == "" || in.Intent != "" || in.Target != (diagnosticruntime.Target{}) {
			return "", diagnostics.ErrInvalid
		}
		plan, err = s.planner.Get(ctx, scope, in.PlanID)
		if err != nil {
			return "", err
		}
		if in.Action == "cancel" {
			plan, err = s.planner.Cancel(ctx, scope, plan.ID)
		}
		if in.Action == "execute" {
			if gate, exists := s.planner.(interface{ ActionsEnabled() bool }); exists && !gate.ActionsEnabled() {
				return "", diagnostics.ErrDisabled
			}
		}
		if in.Action == "execute" && plan.RunID == "" && (plan.State == diagnostics.PlanAwaiting || plan.State == diagnostics.PlanReady) {
			asker := interact.ConfirmerFrom(ctx)
			if asker == nil {
				return "", diagnostics.ErrAuthorization
			}
			now := time.Now().UTC()
			expiry := now.Add(10 * time.Minute)
			if plan.ExpiresAt.Before(expiry) {
				expiry = plan.ExpiresAt
			}
			if !expiry.After(now) {
				return "", diagnostics.ErrStalePlan
			}
			// Only server-defined identifiers and numeric bounds enter the confirmation.
			preview := fmt.Sprintf("Diagnostic plan %s\n", plan.ID)
			for i := range plan.Steps {
				step := &plan.Steps[i]
				preview += fmt.Sprintf("%s; repair=%t; external=%t; reserved sends <= %d; cost known=%t\n", step.DefinitionID, step.Repair, step.External, step.MaxDispatches, step.CostKnown)
				preview += fmt.Sprintf("resource=%s; binding=%s\n", step.ResourceRef, step.ResourceRevision)
			}
			preview += fmt.Sprintf("Additional cost ceiling: %d micro-units. Unknown effects remain fenced; completion does not prove the original goal succeeded.", plan.AdditionalBudgetMicros)
			decision, confirmErr := asker.Confirm(ctx, interact.Confirmation{Nonce: uuid.NewString(), OperationID: plan.ID, Fingerprint: plan.Hash, Reason: interact.ConfirmDiagnosticPlan, Preview: preview, IssuedAt: now, ExpiresAt: expiry}, interact.Actor{UserID: scope.OwnerID})
			if confirmErr != nil || !decision.Approved || decision.Actor.UserID != scope.OwnerID || decision.Standing != "" {
				return "", diagnostics.ErrAuthorization
			}
			if checkErr := s.service.CheckScope(ctx, scope); checkErr != nil {
				return "", checkErr
			}
			plan, err = s.planner.Execute(ctx, scope, plan.ID, plan.Hash, plan.Revision, uuid.NewString())
		}
	default:
		return "", diagnostics.ErrInvalid
	}
	if err != nil {
		return "", err
	}
	if scopeErr := s.service.CheckScope(ctx, scope); scopeErr != nil {
		return "", scopeErr
	}
	plan.Scope = diagnostics.Scope{}
	plan.ProcessID = ""
	plan.RequestDigest = ""
	for i := range plan.Steps {
		if plan.Steps[i].Result != nil {
			projected := diagnostics.OwnerProjection(*plan.Steps[i].Result)
			plan.Steps[i].Result = &projected
		}
	}
	data, err := json.Marshal(plan)
	if err != nil {
		return "", err
	}
	if scopeErr := s.service.CheckScope(ctx, scope); scopeErr != nil {
		return "", scopeErr
	}
	native := diagnostics.Success(diagnostics.VerifyResourceReadback, "diagnostic-plan-control-v1", time.Now().UTC())
	native.DispatchScope = "diagnostic_plan_control"
	native.NativeRef = &diagnostics.NativeRef{Kind: "diagnostic_plan", ID: plan.ID}
	skill.RecordNativeResult(ctx, native)
	return string(data), nil
}
