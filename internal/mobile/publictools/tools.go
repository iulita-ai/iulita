// Package publictools bridges a small allowlist of public information skills
// into fenced mobile turns. It never exposes the general legacy skill registry.
package publictools

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/iulita-ai/iulita/internal/defaults"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/mobile/engine"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/datetime"
	"github.com/iulita-ai/iulita/internal/skill/weather"
	"github.com/iulita-ai/iulita/internal/skill/webfetch"
	"github.com/iulita-ai/iulita/internal/skill/websearch"
)

// Lookup must apply current enablement and capability checks on every lookup.
type Lookup interface {
	Get(string) (skill.Skill, bool)
}

// Tools reuses the configured HTTP/proxy/search clients of these built-ins.
// None reads legacy account memory, credentials or a phone observation. Weather
// uses an explicit location or the code fallback, never memory/IP resolution.
func Tools(registry Lookup) []engine.Tool {
	if registry == nil {
		return nil
	}
	var tools []engine.Tool
	for _, name := range []string{"datetime", "weather", "websearch", "webfetch"} {
		s, ok := registry.Get(name)
		if !ok || s.Name() != name || !builtin(s) {
			continue
		}
		revision := "public-information-v2"
		if bindings, ok := registry.(interface {
			NativeBinding(skill.Skill) (string, bool)
		}); ok {
			binding, valid := bindings.NativeBinding(s)
			if !valid {
				continue
			}
			revision += ":" + binding
		}
		schema := bytes.Clone(s.InputSchema())
		description := s.Description()
		if name == "weather" {
			schema = json.RawMessage(`{"type":"object","properties":{"location":{"type":"string","description":"Known city or explicitly shared coordinates. Omit if unknown: defaults to Иркутск (Irkutsk, Russia). Never infer another city from language, server IP or prior assistant guesses; never use phone data without consent."},"days":{"type":"integer","minimum":1,"maximum":16,"description":"Forecast days starting today; use at least 2 for tomorrow."}},"additionalProperties":false}`)
			description = "Get current weather and forecasts from online weather services. If no city is known, omit location to use the application fallback Иркутск (Irkutsk, Russia). Explicit cities or shared coordinates take precedence."
		}
		tool := engine.Tool{
			Definition: llm.ToolDefinition{Name: name, Description: description, InputSchema: schema},
			Revision:   revision, Effect: "read", Isolated: true,
			RequiredScopes: []string{"chats:write"},
			ExecuteResult: func(ctx context.Context, _ conversations.Fence, input json.RawMessage) (result skill.Result, resultErr error) {
				defer func() {
					// Leave successful reads unset so InvokeFunc can attach their
					// native proof. The engine supplies a fallback for legacy reads.
					if result.Diagnostic == nil && resultErr != nil {
						native := diagnostics.DefaultResult(resultErr)
						result.Diagnostic = &native
					}
				}()
				current, enabled := registry.Get(name)
				if !enabled || current != s {
					return result, engine.Rejection{}
				}
				if len(input) > 8<<10 || !validInput(name, input) {
					native := diagnostics.DefaultResult(nil)
					native.Outcome, native.DispatchState, native.EffectKind, native.EffectState = diagnostics.OutcomeFailed, diagnostics.NotDispatched, diagnostics.EffectNone, diagnostics.EffectStateNone
					native.Cause = &diagnostics.Cause{Category: diagnostics.CategoryValidation, Code: "invalid_input"}
					return skill.Result{Text: `{"status":"invalid_input","message":"Supply valid arguments. For weather, omit location if unknown to use the application fallback Иркутск."}`, Diagnostic: &native}, nil
				}
				parent := ctx
				ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
				defer cancel()
				// Execute the captured built-in, not a later registry replacement.
				var out string
				var err error
				if name == "weather" {
					forecast, ok := s.(interface {
						Forecast(context.Context, string, int) (string, error)
					})
					if !ok {
						return result, engine.Rejection{}
					}
					var v struct {
						Location string `json:"location"`
						Days     int    `json:"days"`
					}
					if json.Unmarshal(input, &v) != nil {
						return result, engine.Rejection{}
					}
					out, err = forecast.Forecast(ctx, defaults.CityOrDefault(v.Location), v.Days)
					if err == nil {
						native := diagnostics.Success(diagnostics.VerifyResourceReadback, "mobile-weather-forecast-read-v1", time.Now().UTC())
						result.Diagnostic = &native
					}
				} else if rich, ok := s.(skill.ResultExecutor); ok {
					result, err = rich.ExecuteResult(ctx, input)
					out = result.Text
				} else {
					out, err = s.Execute(ctx, input)
				}
				if err != nil {
					native := diagnostics.DefaultResult(err)
					native.EffectKind, native.EffectState = diagnostics.EffectNone, diagnostics.EffectStateNone
					result.Diagnostic = &native
					if parent.Err() != nil {
						return result, parent.Err()
					}
					// Network errors can contain credentials/URLs. This public read
					// failed; it has no ambiguous external mutation to replay.
					result.Text = `{"status":"lookup_failed","message":"This public information lookup failed. Do not invent results or infer that the phone is offline."}`
					return result, nil
				}
				if len(out) > 48<<10 {
					out = out[:48<<10]
					for !utf8.ValidString(out) {
						out = out[:len(out)-1]
					}
					out += "\n[truncated]"
				}
				result.Text = out
				return result, nil
			},
		}
		tool.Execute = func(ctx context.Context, fence conversations.Fence, input json.RawMessage) (string, error) {
			result, err := tool.ExecuteResult(ctx, fence, input)
			return result.Text, err
		}
		tools = append(tools, tool)
	}
	return tools
}

func builtin(s skill.Skill) bool {
	switch s.(type) {
	case *datetime.Skill, *weather.Skill, *websearch.Skill, *webfetch.Skill:
		return true
	}
	return false
}

func validInput(name string, input json.RawMessage) bool {
	// Reject null, unknown fields and invalid types before entering legacy code.
	switch name {
	case "weather":
		var v struct {
			Location string `json:"location"`
			Days     int    `json:"days"`
		}
		return decode(input, &v) && len(v.Location) <= 500 && v.Days >= 0 && v.Days <= 16
	case "websearch":
		var v struct {
			Query string `json:"query"`
			Count int    `json:"count"`
		}
		return decode(input, &v) && strings.TrimSpace(v.Query) != "" && len(v.Query) <= 2000 && v.Count >= 0 && v.Count <= 10
	case "webfetch":
		var v struct {
			URL string `json:"url"`
		}
		return decode(input, &v) && strings.TrimSpace(v.URL) != "" && len(v.URL) <= 4000
	case "datetime":
		var v struct {
			Timezone string `json:"timezone"`
		}
		return decode(input, &v) && len(v.Timezone) <= 100
	}
	return false
}

func decode(input json.RawMessage, value any) bool {
	trimmed := bytes.TrimSpace(input)
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(input) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(input))
	d.DisallowUnknownFields()
	return d.Decode(value) == nil
}
