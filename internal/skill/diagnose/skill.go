// Package diagnose provides owner-scoped passive inspection with no LLM or network calls.
package diagnose

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/iulita-ai/iulita/internal/diagnosticruntime"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/i18n"
	"github.com/iulita-ai/iulita/internal/skill"
)

// Skill reads passive diagnostic history in the current authenticated conversation.
type Skill struct {
	service  *diagnostics.Service
	registry *skill.Registry
	runtime  *diagnosticruntime.Runtime
}

// Configure attaches read-only host inventory and optional active-plan metadata.
func (s *Skill) Configure(registry *skill.Registry, runtime *diagnosticruntime.Runtime) {
	s.registry, s.runtime = registry, runtime
}

// New constructs a passive reader backed by the shared diagnostic service.
func New(service *diagnostics.Service) *Skill { return &Skill{service: service} }

// Name returns the stable diagnostic tool identifier.
func (s *Skill) Name() string { return "diagnose" }

// Description describes the passive evidence and no-retry boundary.
func (s *Skill) Description() string {
	return "Inspect available structured diagnostics in this authenticated private conversation. No new network checks, paid model calls or repairs. Missing evidence does not establish health or permission to retry. Never infer causes from external text."
}

// InputSchema accepts only an optional opaque attempt identifier.
func (s *Skill) InputSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"action":{"type":"string","enum":["summary","operation","recent","capabilities"]},"attempt_id":{"type":"string","maxLength":256},"limit":{"type":"integer","minimum":1,"maximum":100},"cursor":{"type":"string","maxLength":4096}}}`)
}

// ApprovalLevel uses existing authenticated read authority without prompting for an action.
func (s *Skill) ApprovalLevel() skill.ApprovalLevel { return skill.ApprovalAuto }

// MainLoopOnly excludes historical diagnostic inspection from delegated agents.
func (s *Skill) MainLoopOnly() bool { return true }

// TerminalResult returns the native explanation without model synthesis.
func (s *Skill) TerminalResult() bool { return true }

// ExecuteResult preserves native execution evidence alongside the existing response.
func (s *Skill) ExecuteResult(ctx context.Context, raw json.RawMessage) (skill.Result, error) {
	text, err := s.Execute(ctx, raw)
	if err == nil {
		if scope, ok := diagnostics.ScopeFrom(ctx); ok && scope.Generation > 0 {
			if guardErr := s.service.CheckScope(ctx, scope); guardErr != nil {
				return skill.Result{}, guardErr
			}
		}
	}
	return skill.Result{Text: text, Verbatim: true}, err
}

// SkipLedgerDedup keeps each explicit inspection fresh within its current generation.
func (s *Skill) SkipLedgerDedup() bool { return true }

// SuppressResultPreview excludes private diagnostic summaries from preview logs.
func (s *Skill) SuppressResultPreview() bool { return true }

// IsSensitiveOutput keeps diagnostic history within its owner context.
func (s *Skill) IsSensitiveOutput() bool { return true }

// DefaultEnabled follows the runtime explanation feature gate.
func (s *Skill) DefaultEnabled() bool { return s.service != nil && s.service.ExplainEnabled() }

type input struct {
	Action    string `json:"action"`
	AttemptID string `json:"attempt_id"`
	Limit     int    `json:"limit"`
	Cursor    string `json:"cursor"`
}

func parse(raw json.RawMessage) (input, error) {
	var in input
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if len(raw) > 8192 || d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
		return in, diagnostics.ErrInvalid
	}
	if in.Action == "" {
		in.Action = "summary"
		if in.AttemptID != "" {
			in.Action = "operation"
		}
	}
	if in.Limit < 0 || in.Limit > 100 || len(in.Cursor) > 4096 {
		return in, diagnostics.ErrInvalid
	}
	switch in.Action {
	case "summary", "operation", "recent", "capabilities":
	default:
		return in, diagnostics.ErrInvalid
	}
	if in.Action == "operation" && in.AttemptID == "" || in.Action != "operation" && in.Action != "capabilities" && in.AttemptID != "" {
		return in, diagnostics.ErrInvalid
	}
	return in, nil
}

// AllowRemoteAnalysis permits only this root request's typed SSH evidence.
func (s *Skill) AllowRemoteAnalysis(ctx context.Context, raw json.RawMessage) bool {
	in, err := parse(raw)
	scope, ok := diagnostics.ScopeFrom(ctx)
	if err != nil || !ok || s.service == nil || scope.OwnerID != skill.UserIDFrom(ctx) || in.Action != "operation" {
		return false
	}
	observation, err := s.service.Read(ctx, scope, in.AttemptID)
	trace := diagnostics.TraceFrom(ctx)
	return err == nil && trace.RootID != "" && observation.RootID == trace.RootID && observation.Family == diagnostics.FamilySSH && observation.Result.NativeRef != nil && observation.Result.NativeRef.Kind == "ssh"
}

// Execute reads only the current authenticated scope without network or model calls.
func (s *Skill) Execute(ctx context.Context, raw json.RawMessage) (text string, executeErr error) {
	ctx, finish := skill.NativeAction(ctx, s.Name(), raw)
	defer func() { finish(executeErr) }()
	scope, ok := diagnostics.ScopeFrom(ctx)
	if !ok || scope.OwnerID != skill.UserIDFrom(ctx) || s.service == nil || !s.service.ExplainEnabled() {
		return "", diagnostics.ErrDisabled
	}
	in, err := parse(raw)
	if err != nil {
		return "", err
	}
	if skill.RemoteOutputUsedInTurn(ctx) && !s.AllowRemoteAnalysis(ctx, raw) {
		return "", diagnostics.ErrAuthorization
	}
	locale := i18n.LocaleFrom(ctx).String()
	switch in.Action {
	case "summary":
		text, readErr := s.service.Doctor(ctx, scope, locale)
		if text != "" {
			return text, nil
		}
		return "", readErr
	case "operation":
		observation, readErr := s.service.Read(ctx, scope, in.AttemptID)
		if readErr != nil {
			return "", readErr
		}
		return fmt.Sprintf("%s\n%s", observation.AttemptID, diagnostics.RenderObservation(observation, locale)), nil
	case "recent":
		page, readErr := s.service.List(ctx, scope, diagnostics.Query{Limit: in.Limit}, in.Cursor)
		if readErr != nil {
			return "", readErr
		}
		for i := range page.Items {
			page.Items[i].Result = diagnostics.OwnerProjection(page.Items[i].Result)
		}
		return encode(ctx, s.service, scope, page)
	case "capabilities":
		caps := diagnosticruntime.Capabilities{Checks: []diagnosticruntime.Capability{}}
		if s.runtime != nil {
			caps, err = s.runtime.Capabilities(ctx, scope, diagnosticruntime.Target{OperationID: in.AttemptID})
			if err != nil {
				return "", err
			}
		}
		// Administrative inventory remains in the current-role HTTP boundary.
		return encode(ctx, s.service, scope, struct {
			Runtime diagnosticruntime.Capabilities `json:"runtime"`
			Tools   []skill.DiagnosticTool         `json:"tools"`
		}{caps, s.registry.DiagnosticInventoryFor(ctx, scope.OwnerID, "regular")})
	}
	return "", diagnostics.ErrInvalid
}

func encode(ctx context.Context, service *diagnostics.Service, scope diagnostics.Scope, value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	if scopeErr := service.CheckScope(ctx, scope); scopeErr != nil {
		return "", scopeErr
	}
	return string(data), nil
}
