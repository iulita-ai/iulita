package mcpclient

import (
	"strings"
	"testing"
)

func TestSetupURLOnlyUsesTrustedCallback(t *testing.T) {
	const suffix = "/api/mcp/oauth/callback"
	const id = "46dc8c26-d1a4-4c64-b3aa-cd86c296d321"
	for _, base := range []string{"https://iulita.example", "https://iulita.example:443/dashboard"} {
		for _, target := range []string{"", id} {
			link, err := SetupURL(base+suffix, target)
			if target == "" {
				target = "select"
			}
			if err != nil || link != base+"/mcp?authorize="+target {
				t.Fatalf("unexpected setup link %q %v", link, err)
			}
		}
	}
	for _, base := range []string{"", "http://iulita.example", "https://localhost", "https://127.0.0.1",
		"https://user@iulita.example", "https://iulita.example:8443", "https://iulita.example/..",
		"https://iulita.example/a//b", "https://iulita.example/%2e", "https://iulita.example/?redirect=",
		"https://iulita.example/#", "https://iulita.example/\\other"} {
		if link, err := SetupURL(base+suffix, id); err == nil || link != "" {
			t.Errorf("accepted unsafe origin or path %q", base)
		}
	}
	for _, target := range []string{"select", "label", id + "&next=evil", strings.ToUpper(id), "00000000-0000-0000-0000-000000000000"} {
		if link, err := SetupURL("https://iulita.example"+suffix, target); err == nil || link != "" {
			t.Error("accepted invalid target")
		}
	}
	for _, invalid := range []string{"/callback", suffix + "/", suffix + "?code=abc", suffix + "#secret"} {
		if link, err := SetupURL("https://iulita.example"+invalid, ""); err == nil || link != "" {
			t.Error("accepted noncanonical callback")
		}
	}
}
