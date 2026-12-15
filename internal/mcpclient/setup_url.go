package mcpclient

import (
	"net/url"
	"path"
	"strings"

	"github.com/google/uuid"
)

const (
	oauthCallbackPath = "/api/mcp/oauth/callback"
	// OAuthClientPath serves the installation's public OAuth client metadata.
	OAuthClientPath = "/api/mcp/oauth/client.json"

	fastmailIssuer = "https://api.fastmail.com"
	// FastmailEndpoint is Fastmail's hosted MCP resource.
	FastmailEndpoint = fastmailIssuer + "/mcp"
	// FastmailCallbackPath is reserved for the installation's Fastmail registration.
	FastmailCallbackPath = "/api/mcp/oauth/fastmail/callback"
)

// Only the deployment's configured callback can determine public URLs.
func dashboardURL(redirect, suffix string) (*url.URL, error) {
	u, err := validateEndpoint(redirect)
	if err != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || strings.ContainsAny(redirect, "?#\\%") ||
		u.EscapedPath() != u.Path || path.Clean(u.Path) != u.Path || !strings.HasSuffix(u.Path, oauthCallbackPath) {
		return nil, ErrInvalid
	}
	u.Path = strings.TrimSuffix(u.Path, oauthCallbackPath) + suffix
	return u, nil
}

// FastmailRedirect derives a dedicated public redirect URI from the deployment's
// trusted callback, preserving any reverse proxy path prefix.
func FastmailRedirect(redirect string) (string, error) {
	u, err := dashboardURL(redirect, FastmailCallbackPath)
	if err != nil || len(u.String()) > 4096 {
		return "", ErrInvalid
	}
	return u.String(), nil
}

// OAuthClientID is an HTTPS URL, not a credential. The public metadata must
// advertise precisely the same URL sent in the authorization and token requests.
func OAuthClientID(redirect string) (string, error) {
	u, err := dashboardURL(redirect, OAuthClientPath)
	if err != nil || len(u.String()) > 2048 {
		return "", ErrInvalid
	}
	return u.String(), nil
}

// SetupURL points only to this installation's authenticated dashboard.
// No OAuth state, credential, or provider-supplied URL travels through chat.
func SetupURL(redirect, connectionID string) (string, error) {
	u, err := dashboardURL(redirect, "/mcp")
	if err != nil {
		return "", err
	}
	target := "select"
	if connectionID != "" {
		id, parseErr := uuid.Parse(connectionID)
		if parseErr != nil || id == uuid.Nil || id.String() != connectionID {
			return "", ErrInvalid
		}
		target = connectionID
	}
	u.RawQuery = url.Values{"authorize": {target}}.Encode()
	return u.String(), nil
}
