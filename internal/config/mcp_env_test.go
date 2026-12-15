package config

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestMCPDeploymentEnvironment(t *testing.T) {
	t.Setenv("IULITA_SKILLS_MCP_ENABLED", "true")
	t.Setenv("IULITA_SKILLS_MCP_ALLOWED_ORIGINS", `["https://one.example","https://two.example"]`)
	t.Setenv("IULITA_SKILLS_MCP_OAUTH_REDIRECT", "https://assistant.example/api/mcp/oauth/callback")
	cfg, k, _, err := Load("", testPaths(t))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Skills.MCP.Enabled || !reflect.DeepEqual(cfg.Skills.MCP.AllowedOrigins, []string{"https://one.example", "https://two.example"}) || cfg.Skills.MCP.OAuthRedirect != "https://assistant.example/api/mcp/oauth/callback" {
		t.Fatalf("deployment configuration lost: %+v", cfg.Skills.MCP)
	}
	if k.Exists("skills.mcp.allowed.origins") || k.Exists("skills.mcp.oauth.redirect") {
		t.Fatal("MCP environment leaves were split")
	}
}

func TestMCPRejectsMalformedOriginEnvironment(t *testing.T) {
	for _, value := range []string{"null", "https://one.example,https://two.example", `{"origin":"https://one.example"}`, `[1]`} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("IULITA_SKILLS_MCP_ALLOWED_ORIGINS", value)
			if _, _, _, err := Load("", testPaths(t)); err == nil {
				t.Fatal("malformed deployment allowlist accepted")
			}
		})
	}
}

func TestMCPDefaultsAndExplicitRestrictions(t *testing.T) {
	paths := testPaths(t)
	path := filepath.Join(paths.ConfigDir, "mcp.toml")
	check := func(enabled bool, origins ...string) {
		t.Helper()
		cfg, _, _, err := Load(path, paths)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Skills.MCP.Enabled != enabled || !slices.Equal(cfg.Skills.MCP.AllowedOrigins, origins) {
			t.Fatalf("got %+v, want enabled=%v origins=%v", cfg.Skills.MCP, enabled, origins)
		}
	}
	check(true, "*")
	if err := os.WriteFile(path, []byte("[skills.mcp]\nenabled = false\nallowed_origins = []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check(false)
	t.Setenv("IULITA_SKILLS_MCP_ENABLED", "true")
	t.Setenv("IULITA_SKILLS_MCP_ALLOWED_ORIGINS", `["*"]`)
	check(true, "*")
	t.Setenv("IULITA_SKILLS_MCP_ALLOWED_ORIGINS", `[]`)
	check(true)
	t.Setenv("IULITA_SKILLS_MCP_ENABLED", "false")
	check(false)
}
