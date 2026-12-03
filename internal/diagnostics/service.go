package diagnostics

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

// Options configures observation independently from explanation and active execution.
type Options struct {
	Observe       bool
	Persist       bool
	Explain       bool
	Active        bool
	Recovery      bool
	QueueCapacity int
	QueueBytes    int64
	BatchSize     int
	FlushInterval time.Duration
	WriteTimeout  time.Duration
	Retention     time.Duration
	Clock         func() time.Time
}

// DefaultOptions returns bounded limits with every diagnostic capability disabled.
func DefaultOptions() Options {
	return Options{QueueCapacity: 512, QueueBytes: 4 << 20, BatchSize: 32, FlushInterval: 250 * time.Millisecond, WriteTimeout: 50 * time.Millisecond, Retention: 14 * 24 * time.Hour}
}

// Stats contains finite process counters without owner, route or operation identifiers.
type Stats struct {
	LastFlushUnixNano   int64               `json:"last_flush_unix_nano"`
	WriteLatencyCount   uint64              `json:"write_latency_count"`
	WriteLatencyNanos   uint64              `json:"write_latency_nanos"`
	Outcomes            []OutcomeCount      `json:"outcomes,omitempty"`
	CheckOutcomes       []CheckOutcomeCount `json:"check_outcomes,omitempty"`
	Aggregates          []AggregateCount    `json:"aggregates,omitempty"`
	MaintenanceFailures uint64              `json:"maintenance_failures"`
	MaintenanceDegraded bool                `json:"maintenance_degraded"`
	LastCleanupUnix     int64               `json:"last_cleanup_unix"`
	Queued              int                 `json:"queued"`
	QueueBytes          int64               `json:"queue_bytes"`
	Dropped             uint64              `json:"dropped"`
	Persisted           uint64              `json:"persisted"`
	WriteFailures       uint64              `json:"write_failures"`
	Invalid             uint64              `json:"invalid"`
}

// Service maintains a bounded encrypted projection without owning native execution authority.
type Service struct {
	lastFlushUnixNano   atomic.Int64
	writeLatencyCount   atomic.Uint64
	writeLatencyNanos   atomic.Uint64
	outcomes            map[outcomeKey]uint64
	checkOutcomes       map[CheckOutcome]uint64
	aggregateMu         sync.Mutex
	aggregates          map[aggregateKey]uint64
	maintenanceFailures atomic.Uint64
	maintenanceDegraded atomic.Bool
	lastCleanupUnix     atomic.Int64
	repo                Repository
	cipher              Cipher
	options             Options
	queue               chan StoredRecord
	bytes               atomic.Int64
	dropped             atomic.Uint64
	persisted           atomic.Uint64
	writeFailures       atomic.Uint64
	invalid             atomic.Uint64
	started             atomic.Bool
	closed              atomic.Bool
	startOnce           sync.Once
	stopOnce            sync.Once
	stop                chan struct{}
	done                chan struct{}
	maintenanceDone     chan struct{}
	enqueueMu           sync.RWMutex
	processID           string
}

// NewService validates explicit flags and constructs the bounded diagnostic projection service.
func NewService(repo Repository, cipher Cipher, options Options) (*Service, error) {
	d := DefaultOptions()
	if options.QueueCapacity == 0 {
		options.QueueCapacity = d.QueueCapacity
	}
	if options.QueueBytes == 0 {
		options.QueueBytes = d.QueueBytes
	}
	if options.BatchSize == 0 {
		options.BatchSize = d.BatchSize
	}
	if options.FlushInterval == 0 {
		options.FlushInterval = d.FlushInterval
	}
	if options.WriteTimeout == 0 {
		options.WriteTimeout = d.WriteTimeout
	}
	if options.Retention == 0 {
		options.Retention = d.Retention
	}
	if options.QueueCapacity < 1 || options.QueueCapacity > 512 || options.QueueBytes < 1024 || options.QueueBytes > 4<<20 || options.BatchSize < 1 || options.BatchSize > 32 || options.FlushInterval < time.Millisecond || options.FlushInterval > time.Second || options.WriteTimeout < time.Millisecond || options.WriteTimeout > 100*time.Millisecond || options.Retention < time.Minute || options.Retention > 14*24*time.Hour {
		return nil, ErrInvalid
	}
	if options.Persist && (!options.Observe || repo == nil || cipher == nil) {
		return nil, ErrUnavailable
	}
	if options.Active && (!options.Observe || !options.Persist || !options.Explain) {
		return nil, ErrInvalid
	}
	if options.Recovery && !options.Active {
		return nil, ErrInvalid
	}
	if options.Active {
		if _, ok := repo.(ControlRepository); !ok {
			return nil, ErrUnavailable
		}
	}
	return &Service{repo: repo, cipher: cipher, options: options, queue: make(chan StoredRecord, options.QueueCapacity), stop: make(chan struct{}), done: make(chan struct{}), maintenanceDone: make(chan struct{}), processID: uuid.NewString()}, nil
}

func (s *Service) now() time.Time {
	if s != nil && s.options.Clock != nil {
		return s.options.Clock().UTC()
	}
	return time.Now().UTC()
}

// ExplainEnabled reports whether new passive diagnostic responses are allowed.
func (s *Service) ExplainEnabled() bool { return s != nil && s.options.Explain && !s.closed.Load() }

// ObserveEnabled reports whether new invocation observations are accepted.
func (s *Service) ObserveEnabled() bool { return s != nil && s.options.Observe && !s.closed.Load() }

// PersistEnabled reports whether new encrypted projection writes are enabled.
func (s *Service) PersistEnabled() bool { return s != nil && s.options.Persist && !s.closed.Load() }

// Stats contains finite process counters without owner, route or operation identifiers.
func (s *Service) Stats() Stats {
	if s == nil {
		return Stats{}
	}
	outcomes, checks := s.metricSnapshot()
	return Stats{Queued: len(s.queue), QueueBytes: s.bytes.Load(), Dropped: s.dropped.Load(), Persisted: s.persisted.Load(), WriteFailures: s.writeFailures.Load(), Invalid: s.invalid.Load(), MaintenanceFailures: s.maintenanceFailures.Load(), MaintenanceDegraded: s.maintenanceDegraded.Load(), LastCleanupUnix: s.lastCleanupUnix.Load(), Aggregates: s.aggregateSnapshot(), LastFlushUnixNano: s.lastFlushUnixNano.Load(), WriteLatencyCount: s.writeLatencyCount.Load(), WriteLatencyNanos: s.writeLatencyNanos.Load(), Outcomes: outcomes, CheckOutcomes: checks}
}

// Start creates at most two bounded workers. It must be called at bootstrap;
// no observation creates a goroutine and the original EventBus is not used.
func (s *Service) Start(ctx context.Context) {
	if s == nil {
		return
	}
	s.startOnce.Do(func() {
		if s.options.Persist && !s.closed.Load() {
			s.started.Store(true)
			go s.run(ctx)
		} else {
			close(s.done)
		}
		if s.repo != nil && !s.closed.Load() {
			go s.maintain(ctx)
		} else {
			close(s.maintenanceDone)
		}
	})
}

// Validate checks the closed contract and rejects contradictory or unreviewed fields.
func (o Observation) Validate() error {
	if o.SchemaVersion != SchemaVersion || !o.Scope.Valid() || !opaqueID(o.RootID) || !opaqueID(o.OperationID) || !opaqueID(o.AttemptID) || (o.ParentAttemptID != "" && !opaqueID(o.ParentAttemptID)) || !families[o.Family] || !codePattern.MatchString(o.Action) || o.StartedAt.IsZero() || o.ObservedAt.IsZero() || o.Sequence == 0 {
		return ErrInvalid
	}
	switch o.Source {
	case "assistant", "subagent", "mobile", "dashboard", "service", "scheduler", "delivery", "llm", "channel", "console":
	default:
		return ErrInvalid
	}
	switch o.Lifecycle {
	case LifecycleAdmitted, LifecycleAwaiting, LifecycleRunning, LifecycleReturned, LifecycleFailed, LifecycleCancelled, LifecycleInterrupted:
	default:
		return ErrInvalid
	}
	switch o.Quality {
	case QualityComplete, QualityPartial, QualityDropped, QualityExpired, QualityNativeOnly, QualityLegacy:
	default:
		return ErrInvalid
	}
	if o.Stage != "" && !codePattern.MatchString(o.Stage) {
		return ErrInvalid
	}
	if o.BindingRevision != "" && !opaqueID(o.BindingRevision) {
		return ErrInvalid
	}
	if o.ProcessID != "" && !opaqueID(o.ProcessID) {
		return ErrInvalid
	}
	if o.ReusedFromAttemptID != "" && !opaqueID(o.ReusedFromAttemptID) {
		return ErrInvalid
	}
	return o.Result.Validate()
}

// Observe enqueues only validated scoped metadata and never blocks on a database write.
func (s *Service) Observe(ctx context.Context, observation Observation) bool {
	if !s.ObserveEnabled() {
		return false
	}
	scope, ok := ScopeFrom(ctx)
	if !ok || scope != observation.Scope || observation.Validate() != nil {
		s.invalid.Add(1)
		return false
	}
	if !observation.FinishedAt.IsZero() {
		s.recordOutcome(observation.Family, observation.Result.Outcome)
	}
	if !s.options.Persist {
		return true
	} // current Result remains available to the native renderer; no history is retained.
	if !s.started.Load() || scope.Generation == 0 || ctx.Err() != nil {
		s.dropped.Add(1)
		return false
	}
	// This store is the generic safe projection, not a private artifact store.
	// Filter derived private evidence before size coalescing so truncation can
	// never erase provenance while retaining its private-derived conclusion.
	observation.Result = OwnerProjection(observation.Result)
	if s.dropped.Load() > 0 {
		observation.Quality = QualityPartial
	}
	data, err := json.Marshal(observation)
	for err == nil && len(data) > MaxRecordBytes && len(observation.Result.Facts) > 0 {
		observation.Result.Facts = observation.Result.Facts[:len(observation.Result.Facts)-1]
		observation.Quality = QualityPartial
		data, err = json.Marshal(observation)
	}
	if err != nil || len(data) > MaxRecordBytes {
		s.invalid.Add(1)
		return false
	}
	encrypted, err := s.cipher.Encrypt(string(data))
	if err != nil {
		s.writeFailures.Add(1)
		s.dropped.Add(1)
		return false
	}
	record := StoredRecord{AttemptID: observation.AttemptID, RootID: observation.RootID, OperationID: observation.OperationID, ParentAttemptID: observation.ParentAttemptID, Scope: scope, Sequence: observation.Sequence, StartedAt: observation.StartedAt, ObservedAt: observation.ObservedAt, ExpiresAt: s.now().Add(s.options.Retention), Terminal: !observation.FinishedAt.IsZero(), Ciphertext: encrypted}
	record.ReservedBytes = int64(len(encrypted) + len(record.AttemptID) + len(record.RootID) + len(record.OperationID) + len(record.ParentAttemptID) + len(scope.OwnerID) + len(scope.CallerID) + len(scope.ConversationID) + len(scope.ResourceID) + 512)
	s.enqueueMu.RLock()
	defer s.enqueueMu.RUnlock()
	if s.closed.Load() {
		s.dropped.Add(1)
		return false
	}
	for {
		old := s.bytes.Load()
		if old+record.ReservedBytes > s.options.QueueBytes {
			s.dropped.Add(1)
			return false
		}
		if s.bytes.CompareAndSwap(old, old+record.ReservedBytes) {
			break
		}
	}
	select {
	case s.queue <- record:
		return true
	default:
		s.bytes.Add(-record.ReservedBytes)
		s.dropped.Add(1)
		return false
	}
}

func (s *Service) run(ctx context.Context) {
	defer close(s.done)
	ticker := time.NewTicker(s.options.FlushInterval)
	defer ticker.Stop()
	batch := make([]StoredRecord, 0, s.options.BatchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		s.flush(batch)
		batch = batch[:0]
	}
	for {
		select {
		case record := <-s.queue:
			batch = append(batch, record)
			if len(batch) == s.options.BatchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-ctx.Done():
			flush()
			s.dropRemaining()
			return
		case <-s.stop:
			flush()
			s.dropRemaining()
			return
		}
	}
}

func (s *Service) flush(batch []StoredRecord) {
	ctx, cancel := context.WithTimeout(context.Background(), s.options.WriteTimeout)
	defer cancel()
	started := time.Now()
	err := s.repo.SaveBatch(ctx, batch)
	elapsedNanos := time.Since(started).Nanoseconds()
	if elapsedNanos > 0 {
		s.writeLatencyNanos.Add(uint64(elapsedNanos))
	}
	s.writeLatencyCount.Add(1)
	for i := range batch {
		r := &batch[i]
		s.bytes.Add(-r.ReservedBytes)
	}
	if err != nil {
		s.writeFailures.Add(1)
		s.dropped.Add(uint64(len(batch)))
		return
	}
	s.lastFlushUnixNano.Store(s.now().UnixNano())
	s.persisted.Add(uint64(len(batch)))
}

func (s *Service) dropRemaining() {
	for {
		select {
		case record := <-s.queue:
			s.bytes.Add(-record.ReservedBytes)
			s.dropped.Add(1)
		default:
			return
		}
	}
}

func (s *Service) maintain(ctx context.Context) {
	defer close(s.maintenanceDone)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stop:
			return
		case <-ticker.C:
			s.maintenanceOnce()
		}
	}
}

func (s *Service) maintenanceOnce() {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), s.options.WriteTimeout)
	defer cancel()
	_, err := s.repo.Cleanup(cleanupCtx, s.now(), 100)
	if err != nil {
		s.maintenanceFailures.Add(1)
		s.maintenanceDegraded.Store(true)
		return
	}
	s.lastCleanupUnix.Store(s.now().Unix())
	s.maintenanceDegraded.Store(false)
}

// Close stops admission and bounded workers without replaying native operations.
func (s *Service) Close(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.enqueueMu.Lock()
	s.closed.Store(true)
	s.enqueueMu.Unlock()
	s.stopOnce.Do(func() { close(s.stop) })
	s.Start(context.Background())
	select {
	case <-s.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-s.maintenanceDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) Read(ctx context.Context, scope Scope, attemptID string) (Observation, error) {
	if !s.ExplainEnabled() {
		return Observation{}, ErrDisabled
	}
	if !scope.Valid() || !opaqueID(attemptID) {
		return Observation{}, ErrNotFound
	}
	if s.repo == nil || s.cipher == nil {
		return Observation{}, ErrUnavailable
	}
	generation, err := s.repo.Epoch(ctx, scope)
	if err != nil || generation != scope.Generation {
		return Observation{}, ErrNotFound
	}
	record, err := s.repo.Get(ctx, scope, attemptID)
	if err != nil {
		return Observation{}, err
	}
	observation, err := s.decode(scope, record)
	if err != nil {
		return Observation{}, err
	}
	// Decryption and projection can race a privacy deletion. Delivery callers
	// additionally retain their own last-moment native lifecycle guard.
	generation, err = s.repo.Epoch(ctx, scope)
	if err != nil || generation != scope.Generation {
		return Observation{}, ErrNotFound
	}
	return observation, nil
}

// Get is an alias for API callers; the opaque identifier names one attempt.
func (s *Service) Get(ctx context.Context, scope Scope, attemptID string) (Observation, error) {
	return s.Read(ctx, scope, attemptID)
}

func (s *Service) decode(scope Scope, record StoredRecord) (Observation, error) {
	if record.Scope != scope || !record.ExpiresAt.After(s.now()) {
		return Observation{}, ErrNotFound
	}
	text, err := s.cipher.Decrypt(record.Ciphertext)
	if err != nil || len(text) > MaxRecordBytes {
		return Observation{}, ErrUnavailable
	}
	var observation Observation
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&observation) != nil || decoder.Decode(new(any)) != io.EOF || observation.Validate() != nil || observation.Scope != scope || observation.AttemptID != record.AttemptID || observation.RootID != record.RootID || observation.OperationID != record.OperationID || observation.ParentAttemptID != record.ParentAttemptID || !observation.StartedAt.Equal(record.StartedAt) || !observation.ObservedAt.Equal(record.ObservedAt) || (!observation.FinishedAt.IsZero()) != record.Terminal || observation.Sequence != record.Sequence {
		return Observation{}, ErrUnavailable
	}
	// Generic diagnosis never inherits consent to private originals or facts
	// derived from them. Native artifact routes retain that separate authority.
	observation.Result = OwnerProjection(observation.Result)
	if !record.Terminal && observation.ProcessID != s.processID {
		observation.Lifecycle = LifecycleInterrupted
		observation.Quality = QualityPartial
		observation.Result = DefaultResult(nil)
		observation.Result.Outcome = OutcomeUnknown
	}
	if s.dropped.Load() > 0 {
		observation.Quality = QualityPartial
	}
	return observation, nil
}
