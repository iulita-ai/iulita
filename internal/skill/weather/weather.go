package weather

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/defaults"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/interact"
	"github.com/iulita-ai/iulita/internal/storage"
)

// SkillLookup finds a skill by name. Implemented by skill.Registry.
type SkillLookup interface {
	Get(name string) (skill.Skill, bool)
}

// Skill provides weather forecasts with a deterministic fallback city.
type Skill struct {
	store      storage.Repository
	httpClient *http.Client
	registry   SkillLookup
	mu         sync.RWMutex
	owmKey     string // OpenWeatherMap API key (optional)
}

// New creates a new weather skill.
func New(store storage.Repository, registry SkillLookup, httpClient *http.Client) *Skill {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &Skill{
		store:      store,
		httpClient: httpClient,
		registry:   registry,
	}
}

func (s *Skill) Name() string { return "weather" }

func (s *Skill) Description() string {
	return "Get current weather and forecasts for any location. " +
		"If no location is known, defaults to Иркутск (Irkutsk, Russia), without IP geolocation."
}

func (s *Skill) InputSchema() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"location": {
			"type": "string",
			"description": "Known city or address, or exact lat, lon coordinates explicitly shared by the user. If no city is known, omit location: the tool defaults to Иркутск (Irkutsk, Russia). Never guess another city from language, server IP or earlier assistant guesses."
		},
		"days": {
			"type": "integer",
			"description": "Number of forecast days: 1 (today), 2 (today+tomorrow), up to 16. Default 1."
		}
	}
}`)
}

// OnConfigChanged implements skill.ConfigReloadable.
func (s *Skill) OnConfigChanged(key, value string) {
	if key != "skills.weather.openweathermap_api_key" {
		return
	}
	s.mu.Lock()
	s.owmKey = value
	s.mu.Unlock()
}

type weatherInput struct {
	Location string `json:"location"`
	Days     int    `json:"days"`
}

func (s *Skill) Execute(ctx context.Context, raw json.RawMessage) (string, error) {
	r, err := s.ExecuteResult(ctx, raw)
	return r.Text, err
}

// RequiredDiagnosticProof declares the verification scope required by this tool.
func (s *Skill) RequiredDiagnosticProof(json.RawMessage) diagnostics.VerificationScope {
	return diagnostics.VerifyResourceReadback
}

// ExecuteResult preserves native execution evidence alongside the existing response.
func (s *Skill) ExecuteResult(ctx context.Context, raw json.RawMessage) (out skill.Result, executeErr error) {
	defer func() {
		if out.Diagnostic == nil {
			r := diagnostics.DefaultResult(executeErr)
			out.Diagnostic = &r
		}
	}()
	channel.SetWeatherCard(ctx, nil)
	var in weatherInput
	if err := json.Unmarshal(raw, &in); err != nil {
		skill.NativeBlocked(ctx, diagnostics.CategoryValidation, "invalid_input")
		return out, fmt.Errorf("invalid input: %w", err)
	}

	location := strings.TrimSpace(in.Location)
	days := in.Days
	if days < 1 {
		days = 1
	}
	if days > 16 {
		days = 16
	}
	if location == "" {
		resolved, err := resolveLocation(ctx, s.store, s.registry, interact.PrompterFrom(ctx))
		if err != nil {
			return out, err
		}
		location = defaults.CityOrDefault(resolved)
	}

	result, err := s.Forecast(ctx, location, days)
	if err != nil {
		r := diagnostics.DefaultResult(err)
		r.EffectKind, r.EffectState = diagnostics.EffectNone, diagnostics.EffectStateNone
		out.Diagnostic = &r
		out.Text = fmt.Sprintf("Unable to fetch weather for %q. The service may be temporarily unavailable.", displayLocation(location, location))
		return out, nil // Preserve the model-facing envelope while carrying failure separately.
	}

	r := diagnostics.Result{Outcome: diagnostics.OutcomeSucceeded, DispatchState: diagnostics.Dispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationVerified, VerificationScope: diagnostics.VerifyResourceReadback, VerifierRef: "weather-forecast-read-v1", CheckedAt: time.Now().UTC()}
	return skill.Result{Text: result, Diagnostic: &r}, nil
}

// Forecast fetches an explicit location without consulting account memory,
// interactive prompts or server IP geolocation. Errors remain errors so callers
// can redact transport/provider details before returning them to a model.
func (s *Skill) Forecast(ctx context.Context, location string, days int) (string, error) {
	channel.SetWeatherCard(ctx, nil)
	result, err := s.fetchForecast(ctx, location, days)
	if err != nil {
		return "", err
	}
	if contextErr := ctx.Err(); contextErr != nil {
		return "", contextErr
	}
	channel.SetWeatherCard(ctx, weatherCard(result, location, forecastDays(days)))
	return formatForecast(result, channel.CapsFrom(ctx)), nil
}

func (s *Skill) buildBackendChain() WeatherBackend {
	var backends []WeatherBackend

	s.mu.RLock()
	owmKey := s.owmKey
	s.mu.RUnlock()

	// Primary: Open-Meteo (free, no key).
	backends = append(backends, NewOpenMeteoBackend(s.httpClient))

	// Fallback: wttr.in (free, no key).
	backends = append(backends, NewWttrInBackend(s.httpClient))

	// Optional: OpenWeatherMap (requires key).
	if owmKey != "" {
		backends = append(backends, NewOWMBackend(s.httpClient, owmKey))
	}

	return newFallbackChain(backends...)
}
