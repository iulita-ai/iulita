package config

import "testing"

func TestDiagnosticsDependencies(t *testing.T) {
	on := DiagnosticFeature{Enabled: true}
	for _, invalid := range []DiagnosticsConfig{
		{Persist: on}, {Active: on}, {Recovery: on},
		{Observe: on, Active: on}, {Observe: on, Persist: on, Recovery: on},
	} {
		c := DefaultConfig(&Paths{DataDir: t.TempDir()})
		c.Diagnostics = invalid
		if err := c.Validate(ValidateSetup); err == nil {
			t.Fatalf("accepted %+v", invalid)
		}
	}
	for _, valid := range []DiagnosticsConfig{
		{}, {Explain: on}, {Observe: on}, {Observe: on, Explain: on}, {Observe: on, Persist: on, Explain: on},
		{Observe: on, Persist: on, Explain: on, Active: on, Recovery: on},
	} {
		if err := valid.Validate(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDiagnosticsDefaultsAvailable(t *testing.T) {
	c := DefaultConfig(&Paths{DataDir: t.TempDir()})
	for key, value := range structToMap(c) {
		if len(key) >= 12 && key[:12] == "diagnostics." && value != true {
			t.Fatalf("%s=%v", key, value)
		}
	}
}
