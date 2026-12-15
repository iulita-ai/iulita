package mcp

import (
	"context"
	"net/url"
	"strings"
	"unicode"

	"github.com/iulita-ai/iulita/internal/mcpclient"
	"github.com/iulita-ai/iulita/internal/skill/interact"
)

type setupRequestKey struct{}

// WithSetupRequest provides the owner's own words for disambiguation. Quoted
// material, tool results and previous messages must never supply this text.
func WithSetupRequest(ctx context.Context, text string) context.Context {
	return context.WithValue(ctx, setupRequestKey{}, text)
}

// SetupLink is a navigation result, never an authorization grant. Only a
// private Telegram presenter needs a target. It constructs its own trusted URL.
type SetupLink struct {
	SettingsPath  string `json:"settings_path"`
	RequiresLogin bool   `json:"requires_login"`
	Message       string `json:"message"`
	Target        string `json:"authorization_target,omitempty"`
}

func (s *Skill) setupLink(ctx context.Context, sc mcpclient.Scope, ref string) (string, error) {
	out := SetupLink{
		SettingsPath: "/mcp", RequiresLogin: true,
		Message: "Open MCP connections in your authenticated dashboard. Never send credentials through chat.",
	}
	if _, ok := interact.MCPSetupSenderFrom(ctx); !ok || sc.CallerID != "main" {
		if ref != "" {
			if _, err := s.Service.Connection(ctx, sc, ref); err != nil {
				return "", err
			}
		}
		return encode(out)
	}

	snapshot, err := s.Service.Snapshot(ctx, sc)
	if err != nil {
		return "", err
	}
	text, ok := ctx.Value(setupRequestKey{}).(string)
	if !ok {
		text = ""
	}
	out.Target = setupTarget(snapshot.Connections, strings.TrimSpace(ref), text)
	return encode(out)
}

// Prefer a unique match in the user's message over an inferred model argument.
// A missing, foreign, stale or ambiguous reference yields the same picker.
func setupTarget(connections []mcpclient.Connection, ref, text string) string {
	message := setupWords(text)
	var named, inferred string
	for i := range connections {
		c := &connections[i]
		if c.Transport != "http" || c.OriginBlocked {
			continue
		}
		host := ""
		if origin, err := url.Parse(c.Origin); err == nil {
			host = origin.Hostname()
		}
		if mentionsSetupName(message, c.Label) || mentionsSetupName(message, host) || mentionsSetupName(message, c.ID) {
			named = addSetupCandidate(named, c.ID)
		}
		if ref != "" && (ref == c.ID || strings.EqualFold(ref, c.Label) || strings.EqualFold(ref, host)) {
			inferred = addSetupCandidate(inferred, c.ID)
		}
	}
	if named != "" {
		return named
	}
	if inferred != "" {
		return inferred
	}
	return "select"
}

func addSetupCandidate(current, next string) string {
	if current != "" && current != next {
		return "select"
	}
	return next
}

func setupWords(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), " ")
}

func mentionsSetupName(message, name string) bool {
	key := setupWords(name)
	key = strings.TrimSuffix(strings.TrimPrefix(key, "mcp "), " mcp")
	return key != "" && key != "mcp" && key != "oauth" && strings.Contains(" "+message+" ", " "+key+" ")
}
