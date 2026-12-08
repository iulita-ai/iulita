package browseroauth

import (
	"context"
	"errors"
	"github.com/iulita-ai/iulita/internal/profile"
)

// SavedMemoryReader reads only the explicitly enabled saved-memory view.
type SavedMemoryReader interface {
	ReadMobileSavedKnowledge(context.Context, string) (string, error)
}

// ReadSavedMemory reads the current bounded view at dispatch in ACCOUNT mode.
func (a PasswordAccounts) ReadSavedMemory(ctx context.Context, owner string) (string, error) {
	source, ok := a.Users.(SavedMemoryReader)
	if !ok {
		return "", errors.New("saved account memory unavailable")
	}
	return source.ReadMobileSavedKnowledge(ctx, owner)
}

// ReadRelevantMemory loads only saved owner knowledge relevant to this turn.
func (a PasswordAccounts) ReadRelevantMemory(ctx context.Context, owner, query string) (string, error) {
	if source, ok := a.Users.(interface {
		ReadMobileRelevantKnowledge(context.Context, string, string) (string, error)
	}); ok {
		return source.ReadMobileRelevantKnowledge(ctx, owner, query)
	}
	return a.ReadSavedMemory(ctx, owner)
}

// ConfigurePersonalProfile wires the shared saved profile to a native store.
// A reader always rechecks the native owner and generation when rendering.
func (a PasswordAccounts) ConfigurePersonalProfile(kind string, reader profile.Reader, history profile.BatchReader) profile.Repository {
	store, ok := a.Users.(interface {
		profile.Repository
		RegisterProfileReader(string, profile.Reader, profile.BatchReader)
	})
	if !ok {
		return nil
	}
	store.RegisterProfileReader(kind, reader, history)
	return store
}
