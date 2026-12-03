package sqlite

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/uptrace/bun"
)

type measuredProjectionRepository struct {
	diagnostics.Repository
	mu              sync.Mutex
	attempts        []diagnostics.StoredRecord
	firstFailure    error
	loseCommitReply bool
	commitReplyLost bool
}

func (r *measuredProjectionRepository) SaveBatch(ctx context.Context, records []diagnostics.StoredRecord) error {
	err := r.Repository.SaveBatch(ctx, records)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attempts = append(r.attempts, records...)
	if err != nil && r.firstFailure == nil {
		r.firstFailure = err
	}
	// Lose only the acknowledgement after a real SQLite commit. Reusing the
	// earlier writer-contention error exercises retry without inventing a second
	// native dispatch or depending on the concrete transient-error constructor.
	if err == nil && r.loseCommitReply && !r.commitReplyLost && r.firstFailure != nil {
		r.commitReplyLost = true
		return r.firstFailure
	}
	return err
}

func projectionRetryService(t *testing.T, repository diagnostics.Repository, capacity, batch int) *diagnostics.Service {
	t.Helper()
	cipher, err := config.NewEncryptor(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	options := diagnostics.DefaultOptions()
	options.Observe, options.Persist, options.Explain = true, true, true
	options.QueueCapacity, options.QueueBytes = capacity, 32<<10
	options.BatchSize, options.FlushInterval = batch, 10*time.Millisecond
	service, err := diagnostics.NewService(repository, cipher, options)
	if err != nil {
		t.Fatal(err)
	}
	service.Start(context.Background())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if closeErr := service.Close(ctx); closeErr != nil {
			t.Error(closeErr)
		}
	})
	return service
}

func projectionRetryObservation(scope diagnostics.Scope) diagnostics.Observation {
	now := time.Now().UTC()
	return diagnostics.Observation{
		SchemaVersion: diagnostics.SchemaVersion, Scope: scope,
		RootID: uuid.NewString(), OperationID: uuid.NewString(), AttemptID: uuid.NewString(),
		Source: "assistant", Family: diagnostics.FamilyLocal, Action: "invoke", Stage: "validation",
		Lifecycle: diagnostics.LifecycleReturned, StartedAt: now, ObservedAt: now, FinishedAt: now,
		Sequence: 2, Quality: diagnostics.QualityComplete,
		Result: diagnostics.Result{
			Outcome: diagnostics.OutcomeBlocked, DispatchState: diagnostics.NotDispatched,
			EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone,
			Verification: diagnostics.VerificationUnverified,
			Cause:        &diagnostics.Cause{Category: diagnostics.CategoryValidation, Code: "unknown_timezone", Stage: "validation", RootCauseKnown: true},
		},
	}
}

func waitProjectionCondition(t *testing.T, condition func() bool, message string) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal(message)
}

func holdProjectionWriter(t *testing.T, store *Store) func() {
	t.Helper()
	if err := store.writeReservations.Acquire(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	release := func() { once.Do(func() { store.writeReservations.Release(1) }) }
	t.Cleanup(release)
	return release
}

func TestProjectionRetryRealWriterContentionPreservesTypedCauseAndCiphertext(t *testing.T) {
	store, repository, scope, _ := diagnosticFixture(t)
	measured := &measuredProjectionRepository{Repository: repository, loseCommitReply: true}
	service := projectionRetryService(t, measured, 8, 1)
	ctx := diagnostics.WithScope(context.Background(), scope)
	observation := projectionRetryObservation(scope)
	if err := observation.Validate(); err != nil {
		t.Fatal("retry fixture must be a genuine typed observation", err)
	}
	release := holdProjectionWriter(t, store)
	enqueued := make(chan bool, 1)
	go func() { enqueued <- service.Observe(ctx, observation) }()
	select {
	case ok := <-enqueued:
		if !ok {
			t.Fatal("valid typed terminal observation was not admitted")
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("observation blocked the caller behind the native writer")
	}
	waitProjectionCondition(t, func() bool { return service.Stats().WriteFailures > 0 }, "held writer did not reach diagnostic admission")
	// Cross several flush periods and more than a single 50 ms attempt budget.
	time.Sleep(200 * time.Millisecond)
	if stats := service.Stats(); stats.Dropped != 0 || stats.QueueBytes == 0 || stats.Queued != 1 {
		t.Fatalf("transient contention discarded or uncharged the pending record: %+v", stats)
	}
	release()
	waitProjectionCondition(t, func() bool { return service.Stats().Persisted == 1 && service.Stats().QueueBytes == 0 }, "typed terminal observation never settled after writer release")
	stored, err := repository.Get(context.Background(), scope, observation.AttemptID)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := service.Read(context.Background(), scope, observation.AttemptID)
	if err != nil || decoded.Sequence != 2 || decoded.Result.Outcome != diagnostics.OutcomeBlocked || decoded.Result.Cause == nil || decoded.Result.Cause.Code != "unknown_timezone" || decoded.Result.Cause.Category != diagnostics.CategoryValidation {
		t.Fatal("the actual typed failure was not retained", decoded, err)
	}
	measured.mu.Lock()
	attempts := append([]diagnostics.StoredRecord(nil), measured.attempts...)
	commitReplyLost := measured.commitReplyLost
	measured.mu.Unlock()
	if len(attempts) < 3 || !commitReplyLost {
		t.Fatal("fixture did not exercise contention and lost commit acknowledgement", len(attempts), commitReplyLost)
	}
	for _, attempt := range attempts {
		if attempt != attempts[0] || attempt.Ciphertext != stored.Ciphertext || attempt.ExpiresAt != stored.ExpiresAt {
			t.Fatal("retry changed identity, ciphertext, sequence or expiry")
		}
	}
	var usage struct{ RowCount, Bytes int64 }
	if err = store.db.NewRaw("SELECT row_count,bytes FROM diagnostic_usage WHERE scope_id='global'").Scan(context.Background(), &usage); err != nil || usage.RowCount != 1 || usage.Bytes != stored.ReservedBytes {
		t.Fatal("lost-ack replay duplicated quota accounting", usage, stored.ReservedBytes, err)
	}
	if stats := service.Stats(); stats.Dropped != 0 || stats.Queued != 0 || stats.QueueBytes != 0 {
		t.Fatal("retry did not release its reservation exactly once", stats)
	}
}

func TestProjectionRetryActualSQLiteBusyRecoversWithoutNativeReservation(t *testing.T) {
	_, repository, scope, path := diagnosticFixture(t)
	service := projectionRetryService(t, repository, 8, 1)
	// An independent Store has a different in-process semaphore. This reaches
	// the shipping driver's actual SQLITE_BUSY path rather than TryAcquire.
	locker, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := locker.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	conn, err := locker.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	var releaseOnce sync.Once
	release := func() {
		releaseOnce.Do(func() {
			if _, rollbackErr := conn.ExecContext(context.Background(), "ROLLBACK"); rollbackErr != nil {
				t.Error(rollbackErr)
			}
			if closeErr := conn.Close(); closeErr != nil {
				t.Error(closeErr)
			}
		})
	}
	t.Cleanup(release)
	observation := projectionRetryObservation(scope)
	if !service.Observe(diagnostics.WithScope(context.Background(), scope), observation) {
		t.Fatal("terminal observation was not admitted")
	}
	waitProjectionCondition(t, func() bool {
		for _, failure := range service.Stats().WriteFailureKinds {
			if failure.Kind == diagnostics.ProjectionSQLiteBusy && failure.Count > 0 {
				return true
			}
		}
		return false
	}, "actual SQLite contention did not receive a retryable finite classification")
	if stats := service.Stats(); stats.Dropped != 0 || stats.QueueBytes == 0 {
		t.Fatal("actual SQLite contention discarded the record", stats)
	}
	release()
	waitProjectionCondition(t, func() bool { return service.Stats().Persisted == 1 && service.Stats().QueueBytes == 0 }, "actual SQLite busy did not recover")
	stored, err := service.Read(context.Background(), scope, observation.AttemptID)
	if err != nil || stored.Result.Cause == nil || stored.Result.Cause.Code != "unknown_timezone" {
		t.Fatal("SQLite busy lost the typed cause", stored, err)
	}
}

func TestProjectionRetryClearedAndTombstonedScopesDoNotPoisonHealthyScope(t *testing.T) {
	for _, mode := range []string{"clear", "tombstone"} {
		t.Run(mode, func(t *testing.T) {
			store, repository, staleScope, _ := diagnosticFixture(t)
			healthyScope := staleScope
			healthyScope.OwnerID = uuid.NewString()
			healthyScope.CallerID = healthyScope.OwnerID
			healthyScope.ConversationID = "web:" + healthyScope.OwnerID
			if err := store.CreateUser(context.Background(), &domain.User{ID: healthyScope.OwnerID, Username: healthyScope.OwnerID, PasswordHash: "synthetic"}); err != nil {
				t.Fatal(err)
			}
			service := projectionRetryService(t, repository, 8, 2)
			entered, applyFence, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			done := make(chan error, 1)
			var applyOnce, releaseOnce sync.Once
			apply := func() { applyOnce.Do(func() { close(applyFence) }) }
			releaseWriter := func() { releaseOnce.Do(func() { close(release) }) }
			t.Cleanup(func() { apply(); releaseWriter() })
			go func() {
				done <- store.runWriteTransaction(context.Background(), func(ctx context.Context, tx bun.IDB) error {
					close(entered)
					<-applyFence
					// Use the same transaction/fence as canonical clear or owner
					// deletion, and retain the writer until the fence can commit.
					if mode == "clear" {
						if err := invalidateDiagnosticConversation(ctx, tx, staleScope.ConversationID); err != nil {
							return err
						}
					} else if _, err := tx.ExecContext(ctx, "INSERT INTO diagnostic_owner_tombstones(owner_id) VALUES(?)", staleScope.OwnerID); err != nil {
						return err
					}
					<-release
					return nil
				})
			}()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("canonical writer did not enter")
			}
			stale, healthy := projectionRetryObservation(staleScope), projectionRetryObservation(healthyScope)
			if !service.Observe(diagnostics.WithScope(context.Background(), staleScope), stale) || !service.Observe(diagnostics.WithScope(context.Background(), healthyScope), healthy) {
				t.Fatal("mixed current scopes were not admitted")
			}
			waitProjectionCondition(t, func() bool { return service.Stats().WriteFailures > 0 }, "writer contention was not exercised")
			apply()
			releaseWriter()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("canonical fence did not commit")
			}
			waitProjectionCondition(t, func() bool {
				return service.Stats().Persisted == 1 && service.Stats().Dropped == 1 && service.Stats().QueueBytes == 0
			}, "stale scope poisoned the unrelated healthy terminal record")
			valid, err := service.Read(context.Background(), healthyScope, healthy.AttemptID)
			if err != nil || valid.Result.Cause == nil || valid.Result.Cause.Code != "unknown_timezone" {
				t.Fatal("healthy scope lost its typed failure", valid, err)
			}
			var staleRows int
			if err = store.db.NewRaw("SELECT count(*) FROM diagnostic_operations WHERE attempt_id=?", stale.AttemptID).Scan(context.Background(), &staleRows); err != nil || staleRows != 0 {
				t.Fatal("retry revived cleared/tombstoned data", staleRows, err)
			}
		})
	}
}

func TestProjectionRetryPendingRecordsShareCapacityAndShutdownReleasesBytesOnce(t *testing.T) {
	store, repository, scope, _ := diagnosticFixture(t)
	service := projectionRetryService(t, repository, 2, 1)
	release := holdProjectionWriter(t, store)
	ctx := diagnostics.WithScope(context.Background(), scope)
	if !service.Observe(ctx, projectionRetryObservation(scope)) {
		t.Fatal("first record not admitted")
	}
	waitProjectionCondition(t, func() bool { return service.Stats().WriteFailures > 0 }, "pending retry was not exercised")
	if !service.Observe(ctx, projectionRetryObservation(scope)) {
		t.Fatal("second record not admitted within shared capacity")
	}
	if service.Observe(ctx, projectionRetryObservation(scope)) {
		t.Fatal("channel and pending retries received separate record capacities")
	}
	if stats := service.Stats(); stats.Queued != 2 || stats.QueueBytes <= 0 || stats.QueueBytes > 32<<10 || stats.Dropped != 1 {
		t.Fatal("pending reservations escaped shared caps", stats)
	}
	closing, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	started := time.Now()
	if err := service.Close(closing); err != nil {
		t.Fatal("shutdown could not interrupt bounded retry", err)
	}
	if elapsed := time.Since(started); elapsed >= 2*time.Second {
		t.Fatal("shutdown exceeded its total journal budget", elapsed)
	}
	release()
	if stats := service.Stats(); stats.Queued != 0 || stats.QueueBytes != 0 || stats.Persisted != 0 || stats.Dropped != 3 {
		t.Fatal("shutdown double-released or lost pending accounting", stats)
	}
}
