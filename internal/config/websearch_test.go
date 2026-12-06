package config

import "testing"

func TestWebSearchEnvironmentAndDefault(t *testing.T) {
	// Isolate Load from unrelated credentials on the test host.
	t.Setenv("IULITA_CLAUDE_API_KEY", "test")
	t.Setenv("IULITA_TELEGRAM_TOKEN", "test")
	t.Setenv("IULITA_JWT_SECRET", "test-jwt")
	t.Setenv("IULITA_DEEPSEEK_API_KEY", "test")
	if !DefaultConfig(testPaths(t)).Skills.Web.ExaEnabled {
		t.Fatal("keyless fallback should be enabled by default")
	}
	t.Setenv("IULITA_SKILLS_WEB_API_KEY", "brave-test")
	t.Setenv("IULITA_SKILLS_WEB_KAGI_API_KEY", "kagi-test")
	t.Setenv("IULITA_SKILLS_WEB_EXA_ENABLED", "false")
	cfg, k, _, err := Load("", testPaths(t))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Skills.Web.APIKey != "brave-test" || cfg.Skills.Web.KagiAPIKey != "kagi-test" || cfg.Skills.Web.ExaEnabled || !k.Exists("skills.web.kagi_api_key") || k.Exists("skills.web.kagi.api.key") {
		t.Fatal("web search settings lost their canonical config keys")
	}
}
