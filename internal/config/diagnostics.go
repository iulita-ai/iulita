package config

import (
	"fmt"
	"strconv"
)

// DiagnosticFeature controls one independently enabled runtime capability.
type DiagnosticFeature struct {
	Enabled bool `koanf:"enabled"`
}

// DiagnosticsConfig separates default passive evidence from encrypted action
// availability. Explicit source settings always take precedence over defaults.
type DiagnosticsConfig struct {
	Observe           DiagnosticFeature `koanf:"observe"`
	Persist           DiagnosticFeature `koanf:"persist"`
	Explain           DiagnosticFeature `koanf:"explain"`
	Active            DiagnosticFeature `koanf:"active"`
	Recovery          DiagnosticFeature `koanf:"recovery"`
	explicit          map[string]bool   `koanf:"-"`
	UnavailableReason string            `koanf:"-" json:"unavailable_reason,omitempty"`
}

var diagnosticKeys = []string{"diagnostics.observe.enabled", "diagnostics.persist.enabled", "diagnostics.explain.enabled", "diagnostics.active.enabled", "diagnostics.recovery.enabled"}

// DefaultDiagnostics enables passive self-diagnosis and requests automatic
// encrypted capabilities. Resolve applies actual vault/dependency availability.
func DefaultDiagnostics() DiagnosticsConfig {
	on := DiagnosticFeature{Enabled: true}
	return DiagnosticsConfig{Observe: on, Persist: on, Explain: on, Active: on, Recovery: on}
}

func (c *DiagnosticsConfig) feature(key string) *bool {
	switch key {
	case "diagnostics.observe.enabled":
		return &c.Observe.Enabled
	case "diagnostics.persist.enabled":
		return &c.Persist.Enabled
	case "diagnostics.explain.enabled":
		return &c.Explain.Enabled
	case "diagnostics.active.enabled":
		return &c.Active.Enabled
	case "diagnostics.recovery.enabled":
		return &c.Recovery.Enabled
	}
	return nil
}

// Resolve computes runtime availability without enabling an explicit opt-out.
// Overrides must contain only explicitly persisted values, not merged defaults.
// Explicit durable opt-ins without encryption fail before any plaintext write.
func (c DiagnosticsConfig) Resolve(vaultAvailable bool, overrides func(string) (string, bool)) (DiagnosticsConfig, error) {
	return c.resolve(vaultAvailable, overrides, true)
}

func (c DiagnosticsConfig) resolve(vaultAvailable bool, overrides func(string) (string, bool), strict bool) (DiagnosticsConfig, error) {
	resolved := DefaultDiagnostics()
	resolved.explicit = make(map[string]bool)
	for _, key := range diagnosticKeys {
		value, explicit := c.explicit[key]
		// Programmatic configurations can still opt out without source metadata.
		if c.explicit == nil && !*c.feature(key) {
			value, explicit = false, true
		}
		if overrides != nil {
			if raw, ok := overrides(key); ok {
				parsed, err := strconv.ParseBool(raw)
				if err != nil {
					return DiagnosticsConfig{}, fmt.Errorf("invalid boolean for %s", key)
				}
				value, explicit = parsed, true
			}
		}
		if explicit {
			resolved.explicit[key] = value
			*resolved.feature(key) = value
		}
	}
	disable := func(key, reason string) error {
		if resolved.explicit[key] && *resolved.feature(key) {
			if strict {
				return fmt.Errorf("%s requires %s", key, reason)
			}
			return nil
		}
		*resolved.feature(key) = false
		return nil
	}
	if !vaultAvailable {
		for _, key := range []string{"diagnostics.persist.enabled", "diagnostics.active.enabled", "diagnostics.recovery.enabled"} {
			if err := disable(key, "an encryption key"); err != nil {
				return DiagnosticsConfig{}, err
			}
		}
		resolved.UnavailableReason = "encryption_unavailable"
	}
	if !resolved.Observe.Enabled {
		for _, key := range []string{"diagnostics.persist.enabled", "diagnostics.active.enabled", "diagnostics.recovery.enabled"} {
			if err := disable(key, "diagnostics.observe.enabled"); err != nil {
				return DiagnosticsConfig{}, err
			}
		}
	}
	if !resolved.Persist.Enabled || !resolved.Explain.Enabled {
		if err := disable("diagnostics.active.enabled", "persistence and explanations"); err != nil {
			return DiagnosticsConfig{}, err
		}
	}
	if !resolved.Active.Enabled {
		if err := disable("diagnostics.recovery.enabled", "diagnostics.active.enabled"); err != nil {
			return DiagnosticsConfig{}, err
		}
		if resolved.UnavailableReason == "" {
			resolved.UnavailableReason = "disabled_by_configuration"
		}
	}
	if strict {
		return resolved, resolved.Validate()
	}
	return resolved, nil
}

// Validate checks feature dependencies before runtime services are started.
func (c DiagnosticsConfig) Validate() error {
	if (c.Persist.Enabled || c.Active.Enabled || c.Recovery.Enabled) && !c.Observe.Enabled {
		return fmt.Errorf("diagnostics.observe.enabled is required for diagnostics persistence or actions")
	}
	if c.Active.Enabled && (!c.Persist.Enabled || !c.Explain.Enabled) {
		return fmt.Errorf("active diagnostics require persistence and explanations")
	}
	if c.Recovery.Enabled && !c.Active.Enabled {
		return fmt.Errorf("diagnostics recovery requires active diagnostics")
	}
	return nil
}
