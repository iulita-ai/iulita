package config

import "fmt"

// DiagnosticFeature controls one independently enabled runtime capability.
type DiagnosticFeature struct {
	Enabled bool `koanf:"enabled"`
}

// DiagnosticsConfig separates passive evidence from actions. New installations
// opt into each layer explicitly; the runtime additionally requires encryption.
type DiagnosticsConfig struct {
	Observe  DiagnosticFeature `koanf:"observe"`
	Persist  DiagnosticFeature `koanf:"persist"`
	Explain  DiagnosticFeature `koanf:"explain"`
	Active   DiagnosticFeature `koanf:"active"`
	Recovery DiagnosticFeature `koanf:"recovery"`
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
