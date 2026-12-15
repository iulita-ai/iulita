package mcpclient

import (
	"net/url"
	"path"
	"strings"

	"github.com/google/uuid"
)

// SetupURL points only to this installation's authenticated dashboard.
// No OAuth state, credential, or provider-supplied URL travels through chat.
func SetupURL(redirect, connectionID string) (string, error) {
	const callback = "/api/mcp/oauth/callback"
	u, err := validateEndpoint(redirect)
	if err != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || strings.ContainsAny(redirect, "?#\\%") ||
		u.EscapedPath() != u.Path || path.Clean(u.Path) != u.Path || !strings.HasSuffix(u.Path, callback) {
		return "", ErrInvalid
	}
	target := "select"
	if connectionID != "" {
		id, parseErr := uuid.Parse(connectionID)
		if parseErr != nil || id == uuid.Nil || id.String() != connectionID {
			return "", ErrInvalid
		}
		target = connectionID
	}
	u.Path = strings.TrimSuffix(u.Path, callback) + "/mcp"
	u.RawQuery = url.Values{"authorize": {target}}.Encode()
	return u.String(), nil
}
