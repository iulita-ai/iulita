package diagnostics

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

type projectionTestRepository struct {
	*memoryRepository
	save func(context.Context, []StoredRecord) error
}

func (r *projectionTestRepository) SaveBatch(ctx context.Context, rows []StoredRecord) error {
	return r.save(ctx, rows)
}

func projectionObservation(scope Scope) Observation {
	now := time.Now().UTC()
	return Observation{SchemaVersion: SchemaVersion, Scope: scope, RootID: uuid.NewString(), OperationID: uuid.NewString(), AttemptID: uuid.NewString(), Source: "assistant", Family: FamilyLocal, Action: "invoke", Lifecycle: LifecycleReturned, StartedAt: now, ObservedAt: now, FinishedAt: now, Sequence: 2, Quality: QualityComplete, Result: Failure(CategoryValidation, "unknown_timezone", "validation")}
}
func projectionTestService(t *testing.T, repo Repository, batch int) *Service {
	t.Helper()
	options := DefaultOptions()
	options.Observe, options.Persist, options.Explain = true, true, true
	options.BatchSize, options.FlushInterval = batch, 50*time.Millisecond
	service, err := NewService(repo, newTestCipher(t), options)
	if err != nil {
		t.Fatal(err)
	}
	service.Start(context.Background())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := service.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	return service
}

func TestProjectionDeadlineSplitsUntilBoundedBatchFits(t *testing.T) {
	memory := newMemoryRepository()
	var mu sync.Mutex
	var sizes []int
	repo := &projectionTestRepository{memoryRepository: memory}
	repo.save = func(ctx context.Context, rows []StoredRecord) error {
		mu.Lock()
		sizes = append(sizes, len(rows))
		mu.Unlock()
		if len(rows) > 2 {
			<-ctx.Done()
			return NewProjectionWriteError(ProjectionDeadline)
		}
		return memory.SaveBatch(ctx, rows)
	}
	service := projectionTestService(t, repo, 8)
	scope := testScope()
	scope.Generation = 1
	ctx := WithScope(context.Background(), scope)
	for i := 0; i < 8; i++ {
		observation := projectionObservation(scope)
		// Queue age must not be derived from a native span's start time.
		observation.StartedAt = observation.StartedAt.Add(-time.Hour)
		if !service.Observe(ctx, observation) {
			t.Fatal("valid terminal observation rejected")
		}
	}
	waitPersisted(t, service, 8)
	stats := service.Stats()
	if stats.Dropped != 0 || stats.ProjectionAdaptiveSplits != 2 || stats.ProjectionRetryAttempts == 0 || stats.Queued != 0 || stats.QueueBytes != 0 {
		t.Fatalf("adaptive retries did not settle: %+v", stats)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(sizes) < 6 || sizes[0] != 8 {
		t.Fatal("fixture did not exercise large batch deadline", sizes)
	}
	for _, size := range sizes[2:] {
		if size > 2 {
			t.Fatal("chunk size regressed", sizes)
		}
	}
}

func TestProjectionRetryLimitsAndWithinScopeFairness(t *testing.T) {
	memory := newMemoryRepository()
	calls := 0
	repo := &projectionTestRepository{memoryRepository: memory, save: func(context.Context, []StoredRecord) error {
		calls++
		return NewProjectionWriteError(ProjectionWriterBusy)
	}}
	service, err := NewService(repo, newTestCipher(t), Options{Observe: true, Persist: true})
	if err != nil {
		t.Fatal(err)
	}
	scope := testScope()
	scope.Generation = 1
	entry := queuedProjection{record: StoredRecord{Scope: scope, AttemptID: "first", ReservedBytes: 100}, enqueued: time.Now(), ready: time.Now()}
	service.queued.Store(2)
	service.bytes.Store(200)
	pending := new(projectionPending)
	pending.add(entry, 1)
	second := entry
	second.record.AttemptID = "later"
	pending.add(second, 1)
	group, selected := pending.take(service, time.Now(), true)
	service.writeProjection(group, selected, false)
	_, next := pending.take(service, time.Now(), true)
	if len(next) != 1 || next[0].record.AttemptID != "later" {
		t.Fatal("failed first chunk blocked a later observation", next)
	}
	service.releaseProjection(next[0], true)
	for calls < projectionMaxAttempts {
		group, selected = pending.take(service, time.Now(), true)
		if len(selected) != 1 {
			t.Fatal("retry unexpectedly disappeared", calls)
		}
		service.writeProjection(group, selected, false)
	}
	stats := service.Stats()
	if stats.ProjectionRetryExhausted != 1 || stats.ProjectionRetryAttempts != 7 || stats.Dropped != 1 || stats.Persisted != 1 || stats.Queued != 0 || stats.QueueBytes != 0 {
		t.Fatalf("attempt ceiling or accounting escaped: %+v", stats)
	}
	// The enqueue clock, independently of StartedAt, also has a finite age cap.
	entry.enqueued = time.Now().Add(-projectionMaxAge - time.Millisecond)
	service.queued.Store(1)
	service.bytes.Store(100)
	pending.add(entry, 1)
	_, selected = pending.take(service, time.Now(), true)
	if len(selected) != 0 || service.Stats().ProjectionRetryExpired != 1 || service.Stats().Queued != 0 || service.Stats().QueueBytes != 0 {
		t.Fatal("expired projection retained or attempted")
	}
}

func TestProjectionPermanentFailureNeverRetries(t *testing.T) {
	for _, failure := range []error{ErrUnavailable, ErrInvalid, ErrCapacity, ErrStaleScope, NewProjectionWriteError(ProjectionStorageReadonly)} {
		t.Run(failure.Error(), func(t *testing.T) {
			memory := newMemoryRepository()
			var mu sync.Mutex
			calls := 0
			repo := &projectionTestRepository{memoryRepository: memory, save: func(context.Context, []StoredRecord) error { mu.Lock(); calls++; mu.Unlock(); return failure }}
			service := projectionTestService(t, repo, 1)
			scope := testScope()
			scope.Generation = 1
			if !service.Observe(WithScope(context.Background(), scope), projectionObservation(scope)) {
				t.Fatal("observation rejected")
			}
			deadline := time.Now().Add(time.Second)
			for service.Stats().Queued > 0 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			time.Sleep(30 * time.Millisecond)
			mu.Lock()
			defer mu.Unlock()
			if calls != 1 || service.Stats().ProjectionRetryAttempts != 0 || service.Stats().Dropped != 1 {
				t.Fatal("permanent failure consumed retry loop", calls, service.Stats())
			}
		})
	}
}

func TestProjectionFailureClassificationIsFiniteAndPreservesCompatibility(t *testing.T) {
	for _, kind := range []ProjectionFailureKind{ProjectionWriterBusy, ProjectionSQLiteBusy, ProjectionDeadline, ProjectionStorageFull, ProjectionStorageReadonly, ProjectionStorageCorrupt, ProjectionUnavailable, "SELECT private token"} {
		err := NewProjectionWriteError(kind)
		got, retryable := ProjectionFailureOf(err)
		if !errors.Is(err, ErrUnavailable) || !ValidProjectionFailureKind(got) || retryable != (got == ProjectionWriterBusy || got == ProjectionSQLiteBusy || got == ProjectionDeadline) {
			t.Fatal("invalid projection error", err, got, retryable)
		}
	}
	// Semantic callback denials take precedence even when a nested error is transient.
	got, retryable := ProjectionFailureOf(errors.Join(ErrStaleScope, NewProjectionWriteError(ProjectionDeadline)))
	if got != ProjectionStaleScope || retryable {
		t.Fatal("stale scope became retryable")
	}
}

func TestProjectionCompactionReleasesCiphertextAndShrinksSparseGroups(t *testing.T) {
	service := &Service{}
	scope := testScope()
	scope.Generation = 1
	now := time.Now()
	group := &projectionGroup{scope: scope, chunk: 32, entries: make([]queuedProjection, 512)}
	for i := range group.entries {
		group.entries[i] = queuedProjection{record: StoredRecord{Scope: scope, Ciphertext: "released-private-ciphertext", ReservedBytes: 100}, enqueued: now.Add(-projectionMaxAge - time.Second)}
	}
	group.entries[511].record.Ciphertext = "still-reserved"
	group.entries[511].enqueued = now
	group.entries[511].ready = now.Add(time.Hour)
	oldBacking := group.entries
	groupBacking := []*projectionGroup{group}
	pending := &projectionPending{groups: groupBacking, byScope: map[Scope]*projectionGroup{scope: group}}
	service.queued.Store(512)
	service.bytes.Store(51200)
	_, selected := pending.take(service, now, false)
	if len(selected) != 0 || service.queued.Load() != 1 || service.bytes.Load() != 100 || len(group.entries) != 1 || cap(group.entries) > 2 {
		t.Fatal("sparse group retained uncharged capacity", len(group.entries), cap(group.entries), service.Stats())
	}
	for i := 1; i < len(oldBacking); i++ {
		if oldBacking[i].record.Ciphertext != "" {
			t.Fatal("released ciphertext retained in backing tail", i)
		}
	}
	group.entries[0].enqueued = now.Add(-projectionMaxAge - time.Second)
	pending.take(service, now, false)
	pending.compact()
	if len(pending.groups) != 0 || len(pending.byScope) != 0 || groupBacking[0] != nil || service.bytes.Load() != 0 || service.queued.Load() != 0 {
		t.Fatal("drained group remained reachable or charged")
	}
}
