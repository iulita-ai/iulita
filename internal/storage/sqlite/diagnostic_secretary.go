package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	business "github.com/iulita-ai/iulita/internal/telegrambusiness"
	"github.com/uptrace/bun"
)

// diagnosticSecretaryEpoch reads only native allowlisted metadata. It executes
// on the caller's existing connection, including the reserved writer transaction
// during projection upsert, so native policy erasure and late flush serialize.
func diagnosticSecretaryEpoch(ctx context.Context, db bun.IDB, scope diagnostics.Scope) (uint64, error) {
	if !scope.Private || !diagnosticUUID(scope.ConversationID) || !diagnosticUUID(scope.ResourceID) {
		return 0, diagnostics.ErrStaleScope
	}
	exists, err := tableExists(ctx, db, "telegram_business_connections")
	if err != nil {
		return 0, diagnosticStorageError(ctx, err)
	}
	if !exists {
		return 0, diagnostics.ErrStaleScope
	}
	var rows []struct {
		InstanceID         string
		OwnerTelegramID    int64
		OwnerSecurityEpoch uint64
		Generation         uint64
		Quarantined        bool
	}
	err = db.NewRaw(`SELECT instance_id,
 json_extract(metadata,'$.connection.owner_telegram_id') AS owner_telegram_id,
 json_extract(metadata,'$.connection.owner_security_epoch') AS owner_security_epoch,
 json_extract(metadata,'$.connection.diagnostic_generation') AS generation,
 json_extract(metadata,'$.connection.quarantined') AS quarantined
 FROM telegram_business_connections WHERE owner_id=? AND json_valid(metadata) AND json_extract(metadata,'$.connection.diagnostic_id')=? LIMIT 2`, scope.OwnerID, scope.ResourceID).Scan(ctx, &rows)
	if err != nil {
		return 0, diagnosticStorageError(ctx, err)
	}
	if len(rows) != 1 || rows[0].Quarantined || rows[0].Generation == 0 {
		return 0, diagnostics.ErrStaleScope
	}
	row := &rows[0]
	currentEpoch, err := businessOwnerEpoch(ctx, db, business.Connection{OwnerID: scope.OwnerID, RemoteConnection: business.RemoteConnection{Key: business.Key{InstanceID: row.InstanceID}, OwnerTelegramID: row.OwnerTelegramID}})
	if err != nil {
		if errors.Is(err, business.ErrDenied) || errors.Is(err, sql.ErrNoRows) {
			return 0, diagnostics.ErrStaleScope
		}
		return 0, diagnosticStorageError(ctx, err)
	}
	if currentEpoch != row.OwnerSecurityEpoch {
		return 0, diagnostics.ErrStaleScope
	}
	if scope.ConversationID == scope.ResourceID {
		return row.Generation, nil
	}
	var generation uint64
	err = db.NewRaw(`SELECT json_extract(peer.value,'$.diagnostic_generation')
 FROM telegram_business_connections AS connection,json_each(connection.metadata,'$.peers') AS peer
 WHERE connection.owner_id=? AND json_valid(connection.metadata) AND json_extract(connection.metadata,'$.connection.diagnostic_id')=?
 AND json_extract(peer.value,'$.diagnostic_id')=? AND json_extract(peer.value,'$.policy.enabled')=1
 AND json_extract(peer.value,'$.policy.consent')=1 LIMIT 1`, scope.OwnerID, scope.ResourceID, scope.ConversationID).Scan(ctx, &generation)
	if errors.Is(err, sql.ErrNoRows) || err == nil && generation == 0 {
		return 0, diagnostics.ErrStaleScope
	}
	if err != nil {
		return 0, diagnosticStorageError(ctx, err)
	}
	return generation, nil
}
