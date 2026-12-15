package mcpclient

import (
	"net/url"
	"path"
	"strings"

	"github.com/google/uuid"
)

// OAuthClientPath serves the installation's public OAuth client metadata.
const OAuthClientPath = "/api/mcp/oauth/client.json"

// Only the deployment's configured callback can determine public URLs.
func dashboardURL(redirect, suffix string) (*url.URL, error) {
	const callback = "/api/mcp/oauth/callback"
	u, err := validateEndpoint(redirect)
	if err != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || strings.ContainsAny(redirect, "?#\\%") ||
		u.EscapedPath() != u.Path || path.Clean(u.Path) != u.Path || !strings.HasSuffix(u.Path, callback) {
		return nil, ErrInvalid
	}
	u.Path = strings.TrimSuffix(u.Path, callback) + suffix
	return u, nil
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
