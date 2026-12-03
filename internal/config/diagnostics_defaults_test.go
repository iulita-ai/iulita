package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iulita-ai/iulita/internal/domain"
	"go.uber.org/zap"
)

func diagnosticConfigSource(t *testing.T, text string) *Config {
	t.Helper()
	paths := testPaths(t)
	if err := os.MkdirAll(paths.ConfigDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(paths.ConfigDir, "config.toml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, _, _, err := Load(path, paths)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestDiagnosticsAutomaticAvailabilityUsesVaultAndKeepsPassiveDefaults(t *testing.T) {
	cfg := DefaultConfig(testPaths(t))
	full, err := cfg.Diagnostics.Resolve(true, nil)
	if err != nil || !full.Observe.Enabled || !full.Explain.Enabled || !full.Persist.Enabled || !full.Active.Enabled || !full.Recovery.Enabled {
		t.Fatal(full, err)
	}
	transient, err := cfg.Diagnostics.Resolve(false, nil)
	if err != nil || !transient.Observe.Enabled || !transient.Explain.Enabled || transient.Persist.Enabled || transient.Active.Enabled || transient.Recovery.Enabled || transient.UnavailableReason != "encryption_unavailable" {
		t.Fatal(transient, err)
	}
	// Automatic unavailability is not persisted as an explicit user opt-out.
	availableAgain, err := transient.Resolve(true, nil)
	if err != nil || !availableAgain.Persist.Enabled || !availableAgain.Active.Enabled || !availableAgain.Recovery.Enabled {
		t.Fatal(availableAgain, err)
	}
}

func TestDiagnosticsExplicitSourceOptOutsCascadeOnlyAutomaticDependencies(t *testing.T) {
	for _, feature := range []string{"observe", "persist", "explain", "active", "recovery"} {
		t.Run(feature, func(t *testing.T) {
			cfg := diagnosticConfigSource(t, "[diagnostics."+feature+"]\nenabled = false\n")
			if err := cfg.Validate(ValidateSetup); err != nil {
				t.Fatal("auto dependencies rejected before startup", err)
			}
			resolved, err := cfg.Diagnostics.Resolve(true, nil)
			if err != nil {
				t.Fatal(err)
			}
			if *resolved.feature("diagnostics." + feature + ".enabled") {
				t.Fatal("explicit false enabled", feature)
			}
			if feature != "recovery" && resolved.Recovery.Enabled {
				t.Fatal("dependent automatic recovery enabled")
			}
			if (feature == "observe" || feature == "persist" || feature == "explain" || feature == "active") && resolved.Active.Enabled {
				t.Fatal("dependent automatic actions enabled")
			}
		})
	}
}

func TestDiagnosticsEnvironmentOptOutWinsOverTOML(t *testing.T) {
	t.Setenv("IULITA_DIAGNOSTICS_ACTIVE_ENABLED", "false")
	cfg := diagnosticConfigSource(t, "[diagnostics.active]\nenabled = true\n")
	resolved, err := cfg.Diagnostics.Resolve(true, nil)
	if err != nil || resolved.Active.Enabled || resolved.Recovery.Enabled || !resolved.Observe.Enabled {
		t.Fatal(resolved, err)
	}
}

func TestDiagnosticsExplicitDurableOptInWithoutVaultFailsClosed(t *testing.T) {
	for _, feature := range []string{"persist", "active", "recovery"} {
		t.Run(feature, func(t *testing.T) {
			cfg := diagnosticConfigSource(t, "[diagnostics."+feature+"]\nenabled = true\n")
			if _, err := cfg.Diagnostics.Resolve(false, nil); err == nil || !strings.Contains(err.Error(), "encryption key") {
				t.Fatal("explicit durable requirement silently degraded", err)
			}
		})
	}
}

func TestDiagnosticsFinalDBPrecedenceCanResolveLowerSourceContradiction(t *testing.T) {
	cfg := diagnosticConfigSource(t, "[diagnostics.observe]\nenabled = false\n[diagnostics.persist]\nenabled = true\n")
	overrides := &overrideRepo{rows: []domain.ConfigOverride{{Key: "diagnostics.observe.enabled", Value: "true"}}}
	values := NewStore(cfg, nil, overrides, nil, zap.NewNop())
	if err := values.LoadOverrides(context.Background()); err != nil {
		t.Fatal(err)
	}
	resolved, err := cfg.Diagnostics.Resolve(true, values.Get)
	if err != nil || !resolved.Observe.Enabled || !resolved.Persist.Enabled || !resolved.Active.Enabled || !resolved.Recovery.Enabled {
		t.Fatal("higher source ignored", resolved, err)
	}
	overrides.rows = []domain.ConfigOverride{{Key: "diagnostics.active.enabled", Value: "false"}, {Key: "diagnostics.observe.enabled", Value: "true"}}
	if err = values.LoadOverrides(context.Background()); err != nil {
		t.Fatal(err)
	}
	resolved, err = cfg.Diagnostics.Resolve(true, values.Get)
	if err != nil || resolved.Active.Enabled || resolved.Recovery.Enabled {
		t.Fatal("persisted explicit false ignored", resolved, err)
	}
}
