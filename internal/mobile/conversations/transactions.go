package conversations

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"sync"
	"time"
)

type transactionKey struct{}
type repoRequest struct {
	repository *Repository
	tx         *repoTx
	done       bool
}
type repoTx struct {
	*sql.Tx
	owns    bool
	release func()
	once    sync.Once
	change  func(string)
	changed map[string]struct{}
	parent  *repoTx
}

// Commit commits the transaction boundary owned by this operation.
func (t *repoTx) Commit() error {
	if !t.owns {
		return nil
	}
	defer t.once.Do(t.release)
	if err := t.Tx.Commit(); err != nil {
		return err
	}
	for owner := range t.changed {
		t.change(owner)
	}
	return nil
}

func (t *repoTx) changedOwner(owner string) {
	if t.parent != nil {
		t.parent.changedOwner(owner)
		return
	}
	if t.change == nil {
		return
	}
	if t.changed == nil {
		t.changed = make(map[string]struct{})
	}
	t.changed[owner] = struct{}{}
}

// Rollback rolls back the transaction boundary owned by this operation.
func (t *repoTx) Rollback() error {
	if !t.owns {
		return nil
	}
	defer t.once.Do(t.release)
	return t.Tx.Rollback()
}
func (r *Repository) begin(ctx context.Context) (*repoTx, error) {
	if root, ok := ctx.Value(transactionKey{}).(*repoRequest); ok {
		if root.repository != r || root.done {
			return nil, ErrConflict
		}
		return &repoTx{Tx: root.tx.Tx, parent: root.tx}, nil
	}
	// Queue local writers before occupying pooled connections or SQLite's
	// unfair busy handler. BEGIN IMMEDIATE remains the cross-process fence.
	if err := r.writers.Acquire(ctx, 1); err != nil {
		return nil, err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		r.writers.Release(1)
		return nil, err
	}
	owned := &repoTx{Tx: tx, owns: true, change: r.browserChange, release: func() { r.writers.Release(1) }}
	handedOff := false
	defer func() {
		if !handedOff {
			owned.Rollback() //nolint:errcheck,gosec // Preserve verifier errors/panics, releasing the unreturned transaction.
		}
	}()
	if err = verify(ctx); err != nil {
		return nil, err
	}
	handedOff = true
	return owned, nil
}

// execWriter queues a short internal metadata write without replaying it.
// A request transaction must use its existing connection instead of reacquiring.
func (r *Repository) execWriter(ctx context.Context, query string, args ...any) error {
	if root, ok := ctx.Value(transactionKey{}).(*repoRequest); ok {
		if root.repository != r || root.done {
			return ErrConflict
		}
		_, err := root.tx.ExecContext(ctx, query, args...)
		return err
	}
	if err := r.writers.Acquire(ctx, 1); err != nil {
		return err
	}
	defer r.writers.Release(1)
	_, err := r.db.ExecContext(ctx, query, args...)
	return err
}

// Operation commits the mutation and its response in the SAME transaction.
// payload must be a canonical semantic encoding, without transport credentials.
// Callbacks are synchronous and must not perform external effects or retain ctx.
func (r *Repository) Operation(ctx context.Context, owner, client, method, id string, payload []byte, fn func(context.Context) ([]byte, error), scope ...string) (responseBody []byte, wasReplayed bool, returnErr error) {
	safety := method == "ClearHistory" || method == "CancelTurn"
	return r.operation(ctx, owner, client, method, id, payload, fn, safety, scope...)
}

func (r *Repository) operation(ctx context.Context, owner, client, method, id string, payload []byte, fn func(context.Context) ([]byte, error), safety bool, scope ...string) (responseBody []byte, wasReplayed bool, returnErr error) {
	if !validID(owner) || !validID(id) || client == "" || method == "" || len(payload) > 2<<20 {
		return nil, false, ErrInvalid
	}
	if ctx.Value(transactionKey{}) != nil {
		return nil, false, ErrConflict
	}
	tx, err := r.begin(ctx)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback() //nolint:errcheck // Cleanup only; preserve the operation result.
	root := &repoRequest{repository: r, tx: tx}
	defer func() { root.done = true }()
	digest := sha256.Sum256(payload)
	// Bodies are a bounded cache; compact effect/digest tombstones never expire.
	if _, err = tx.ExecContext(ctx, `UPDATE mobile_operations SET response=X'',redacted=1 WHERE owner_id=? AND redacted=0 AND created_at<?`, owner, time.Now().Add(-7*24*time.Hour).Unix()); err != nil {
		return nil, false, err
	}
	var old, response []byte
	var redacted bool
	err = tx.QueryRowContext(ctx, `SELECT digest,response,redacted FROM mobile_operations WHERE owner_id=? AND client_id=? AND method=? AND id=?`, owner, client, method, id).Scan(&old, &response, &redacted)
	if err == nil {
		if !bytes.Equal(old, digest[:]) {
			return nil, false, ErrIdempotency
		}
		if redacted {
			return nil, false, ErrResync
		}
		return response, true, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	var count, cachedBytes int
	if checkErr2 := tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(length(response)),0) FROM mobile_operations WHERE owner_id=? AND redacted=0`, owner).Scan(&count, &cachedBytes); checkErr2 != nil {
		return nil, false, checkErr2
	}
	full := count >= 10000 || cachedBytes >= 16<<20
	if full && !safety {
		return nil, false, ErrQueueFull
	}
	response, err = fn(context.WithValue(ctx, transactionKey{}, root))
	if err != nil {
		return nil, false, err
	}
	if len(response) > 2<<20 {
		return nil, false, ErrInvalid
	}
	if cachedBytes+len(response) > 16<<20 {
		if !safety {
			return nil, false, ErrQueueFull
		}
		full = true
	}
	stored := response
	redacted = false
	if full && safety {
		stored = []byte{}
		redacted = true
	}
	conversation := ""
	if len(scope) > 0 {
		conversation = scope[0]
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO mobile_operations(owner_id,client_id,method,id,digest,response,created_at,conversation_id,redacted) VALUES(?,?,?,?,?,?,?,?,?)`, owner, client, method, id, digest[:], stored, time.Now().Unix(), conversation, redacted)
	if err != nil {
		return nil, false, err
	}
	return response, false, tx.Commit()
}
