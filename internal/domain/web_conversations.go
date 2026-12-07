package domain

import (
	"strings"

	"github.com/google/uuid"
)

// WebConversationOwner only recognizes exact internal UUID routes. Arbitrary
// channel aliases with a web-looking prefix are never migration authority.
func WebConversationOwner(key string) (string, bool) {
	owner, ok := strings.CutPrefix(key, "web:")
	if !ok {
		return "", false
	}
	id, err := uuid.Parse(owner)
	return owner, err == nil && id != uuid.Nil && id.String() == owner
}
