package sqlite

import (
	"context"
	"math"
	"reflect"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	business "github.com/iulita-ai/iulita/internal/telegrambusiness"
	"github.com/uptrace/bun"
)

// DiagnosticScope reads only native metadata and checks the current owner epoch.
func (r *TelegramBusinessRepository) DiagnosticScope(ctx context.Context, scope business.Scope) (diagnostics.Scope, error) {
	if !validBusinessKey(scope.Key) || !diagnosticUUID(scope.OwnerID) {
		return diagnostics.Scope{}, business.ErrDenied
	}
	row, err := readBusinessRow(ctx, r.store.db, scope.Key)
	if err != nil || row == nil || row.OwnerID != scope.OwnerID {
		return diagnostics.Scope{}, business.ErrDenied
	}
	state, err := r.decodeForScope(ctx, r.store.db, row, false, "")
	if err != nil {
		return diagnostics.Scope{}, err
	}
	connection := state.Connection
	if connection.OwnerID != scope.OwnerID || connection.DiagnosticID == "" || connection.Quarantined {
		return diagnostics.Scope{}, business.ErrDenied
	}
	result := diagnostics.Scope{OwnerID: scope.OwnerID, CallerID: scope.OwnerID, ConversationID: connection.DiagnosticID, ResourceID: connection.DiagnosticID, Generation: connection.DiagnosticGeneration, Domain: diagnostics.DomainSecretary, Private: true}
	if scope.PeerID != 0 {
		peer := state.Peers[scope.PeerID]
		if peer == nil {
			return result, nil // Unknown peers disclose only the authenticated account admission.
		}
		if peer.Policy.Enabled && peer.Policy.Consent {
			result.ConversationID, result.Generation = peer.DiagnosticID, peer.DiagnosticGeneration
		}
	}
	if result.ConversationID == "" || result.Generation == 0 {
		return diagnostics.Scope{}, business.ErrUnavailable
	}
	return result, nil
}

// Diagnostic identity is host generated and survives ordinary content updates.
// Epoch changes and erasure invalidate the projection in the SAME native writer
// transaction; the callback cannot supply or reset an old identity/generation.
func bindBusinessDiagnosticScopes(ctx context.Context, db bun.IDB, before, current *business.State) error {
	old := before.Connection
	current.Connection.DiagnosticID = old.DiagnosticID
	current.Connection.DiagnosticGeneration = old.DiagnosticGeneration
	if current.Connection.DiagnosticID == "" {
		current.Connection.DiagnosticID = uuid.NewString()
		current.Connection.DiagnosticGeneration = 1
	}
	changed := old.Epoch != current.Connection.Epoch || old.OwnerSecurityEpoch != current.Connection.OwnerSecurityEpoch || old.OwnerID != current.Connection.OwnerID
	if changed && old.DiagnosticID != "" {
		if current.Connection.DiagnosticGeneration >= math.MaxInt64 {
			return business.ErrQuota
		}
		current.Connection.DiagnosticGeneration++
		if err := invalidateDiagnosticConversation(ctx, db, old.DiagnosticID); err != nil {
			return err
		}
	}
	for id, peer := range current.Peers {
		if peer == nil {
			return business.ErrDenied
		}
		prior := before.Peers[id]
		if prior == nil || prior.DiagnosticID == "" {
			peer.DiagnosticID = uuid.NewString()
			peer.DiagnosticGeneration = 1
			continue
		}
		peer.DiagnosticID, peer.DiagnosticGeneration = prior.DiagnosticID, prior.DiagnosticGeneration
		if changed || !reflect.DeepEqual(prior.Policy, peer.Policy) || peer.ReplayAfter.After(prior.ReplayAfter) || businessMessagesErased(prior, peer) {
			if peer.DiagnosticGeneration >= math.MaxInt64 {
				return business.ErrQuota
			}
			peer.DiagnosticGeneration++
			if err := invalidateDiagnosticConversation(ctx, db, prior.DiagnosticID); err != nil {
				return err
			}
		}
	}
	for id, peer := range before.Peers {
		if peer != nil && peer.DiagnosticID != "" && current.Peers[id] == nil {
			if err := invalidateDiagnosticConversation(ctx, db, peer.DiagnosticID); err != nil {
				return err
			}
		}
	}
	return nil
}

func businessMessagesErased(before, current *business.Peer) bool {
	now := make(map[int]business.Message, len(current.Messages))
	for i := range current.Messages {
		message := current.Messages[i]
		now[message.ID] = message
	}
	for i := range before.Messages {
		message := before.Messages[i]
		if message.Deleted {
			continue
		}
		replacement, ok := now[message.ID]
		if !ok || replacement.Deleted || message.Text != "" && replacement.Text == "" || len(message.Media) > 0 && len(replacement.Media) == 0 {
			return true
		}
	}
	return false
}
