package mcp

import (
	"testing"

	"github.com/iulita-ai/iulita/internal/mcpclient"
)

func TestSetupTarget(t *testing.T) {
	connections := []mcpclient.Connection{
		{ID: "one", Label: "Fastmail MCP", Transport: "http", Origin: "https://mail.example"},
		{ID: "two", Label: "Docs", Transport: "http", Origin: "https://docs.example"},
		{ID: "three", Label: "docs", Transport: "http", Origin: "https://other.example"},
		{ID: "four", Label: "Blocked", Transport: "http", OriginBlocked: true},
		{ID: "five", Label: "Local", Transport: "stdio"},
	}
	for _, tc := range []struct{ ref, text, want string }{
		{"one", "", "one"},
		{"FASTMAIL mcp", "", "one"},
		{"", "Дай ссылку на вход в MCP Fastmail", "one"},
		{"two", "OAuth для fastmail", "one"},
		{"MAIL.EXAMPLE", "", "one"},
		{"", "Авторизуй MCP docs.example", "select"},
		{"docs", "", "select"},
		{"", "Авторизуй Fastmail и Docs", "select"},
		{"", "Авторизуй MCP", "select"},
		{"", "Авторизуй MCP SuperFastmail", "select"},
		{"unknown", "", "select"},
		{"four", "Blocked", "select"},
		{"five", "Local", "select"},
	} {
		if got := setupTarget(connections, tc.ref, tc.text); got != tc.want {
			t.Errorf("setupTarget(%q, %q) = %q, want %q", tc.ref, tc.text, got, tc.want)
		}
	}
}
