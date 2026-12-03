package datetime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"

	"github.com/iulita-ai/iulita/internal/defaults"
	"github.com/iulita-ai/iulita/internal/llm"
)

// SynthesisRouteHint implements skill.SynthesisModelDeclarer.
func (s *Skill) SynthesisRouteHint() string { return llm.RouteHintCheap }

// Skill returns the current date, time, timezone, and unix timestamp.
type Skill struct{}

var errUnknownTimezone = errors.New("requested time zone is unrecognized or unavailable")

func New() *Skill { return &Skill{} }

func (s *Skill) Name() string        { return "datetime" }
func (s *Skill) Description() string { return "Get the current date, time, and timezone." }

func (s *Skill) InputSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"timezone": {
				"type": "string",
				"description": "IANA timezone, e.g. Europe/Helsinki. If omitted or blank, defaults to Asia/Irkutsk (UTC+08:00). An explicitly requested timezone, including UTC, takes precedence; an invalid or unavailable timezone returns an error."
			}
		}
	}`)
}

type input struct {
	Timezone string `json:"timezone"`
}

// Execute validates and performs the native action with bounded diagnostic evidence.
func (s *Skill) Execute(ctx context.Context, raw json.RawMessage) (nativeText string, nativeErr error) {
	ctx, finishNative := skill.NativeAction(ctx, s.Name(), raw)
	defer func() { finishNative(nativeErr) }()
	var in input
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			skill.NativeBlocked(ctx, diagnostics.CategoryValidation, "invalid_input")
			return "", fmt.Errorf("invalid input: %w", err)
		}
	}

	in.Timezone = defaults.TimezoneOrDefault(in.Timezone)
	loc, err := time.LoadLocation(in.Timezone)
	if err != nil {
		skill.NativeValidationFailure(ctx, "unknown_timezone")
		return "", errUnknownTimezone
	}

	now := time.Now().In(loc)
	return fmt.Sprintf("Date: %s\nTime: %s\nTimezone: %s\nUnix: %d",
		now.Format("2006-01-02"),
		now.Format("15:04:05"),
		loc.String(),
		now.Unix(),
	), nil
}
