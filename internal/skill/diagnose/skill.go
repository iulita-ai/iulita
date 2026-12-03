// Package diagnose provides owner-scoped passive inspection with no LLM or network calls.
package diagnose

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/i18n"
	"github.com/iulita-ai/iulita/internal/skill"
)

// Skill reads passive diagnostic history in the current authenticated conversation.
type Skill struct{ service *diagnostics.Service }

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
	return json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"attempt_id":{"type":"string","maxLength":256}}}`)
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

// Execute reads only the current authenticated scope without network or model calls.
func (s *Skill) Execute(ctx context.Context, raw json.RawMessage) (string, error) {
	scope, ok := diagnostics.ScopeFrom(ctx)
	if !ok || scope.OwnerID != skill.UserIDFrom(ctx) || s.service == nil || !s.service.ExplainEnabled() {
		return "", diagnostics.ErrDisabled
	}
	var in struct {
		AttemptID string `json:"attempt_id"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
		return "", diagnostics.ErrInvalid
	}
	locale := i18n.LocaleFrom(ctx).String()
	if in.AttemptID == "" {
		text, err := s.service.Doctor(ctx, scope, locale)
		if text != "" {
			return text, nil
		}
		return "", err
	}
	o, err := s.service.Read(ctx, scope, in.AttemptID)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s\n%s", o.AttemptID, diagnostics.RenderObservation(o, locale)), nil
}
