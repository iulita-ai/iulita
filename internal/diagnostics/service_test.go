package diagnostics

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

type testCipher struct{ aead cipher.AEAD }

func newTestCipher(t *testing.T) *testCipher {
	t.Helper()
	block, err := aes.NewCipher(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	return &testCipher{aead}
}
func (c *testCipher) Encrypt(value string) (string, error) {
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(c.aead.Seal(nonce, nonce, []byte(value), nil)), nil
}
func (c *testCipher) Decrypt(value string) (string, error) {
	data, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(data) < c.aead.NonceSize() {
		return "", ErrUnavailable
	}
	plain, err := c.aead.Open(nil, data[:c.aead.NonceSize()], data[c.aead.NonceSize():], nil)
	return string(plain), err
}

type memoryRepository struct {
	mu         sync.Mutex
	records    map[string]StoredRecord
	generation uint64
	block      bool
	fail       bool
}

func newMemoryRepository() *memoryRepository {
	return &memoryRepository{records: map[string]StoredRecord{}, generation: 1}
}
func (r *memoryRepository) Epoch(_ context.Context, _ Scope) (uint64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.generation, nil
}
func (r *memoryRepository) SaveBatch(ctx context.Context, records []StoredRecord) error {
	r.mu.Lock()
	block, fail := r.block, r.fail
	r.mu.Unlock()
	if block {
		<-ctx.Done()
		return ctx.Err()
	}
	if fail {
		return ErrUnavailable
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range records {
		record := &records[i]
		if record.Scope.Generation != r.generation {
			continue
		}
		old, exists := r.records[record.AttemptID]
		if exists && (old.Sequence >= record.Sequence || old.Terminal && !record.Terminal) {
			continue
		}
		r.records[record.AttemptID] = *record
	}
	return nil
}
func (r *memoryRepository) Get(_ context.Context, scope Scope, id string) (StoredRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	record, ok := r.records[id]
	if !ok || record.Scope != scope || scope.Generation != r.generation {
		return StoredRecord{}, ErrNotFound
	}
	return record, nil
}
func (r *memoryRepository) List(_ context.Context, scope Scope, q Query) ([]StoredRecord, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := []StoredRecord{}
	for id := range r.records {
		record := r.records[id]
		if record.Scope != scope || record.Scope.Generation != r.generation || q.RootID != "" && record.RootID != q.RootID || record.StartedAt.After(q.Before) {
			continue
		}
		if !q.AfterStartedAt.IsZero() && (record.StartedAt.After(q.AfterStartedAt) || record.StartedAt.Equal(q.AfterStartedAt) && record.AttemptID >= q.AfterAttemptID) {
			continue
		}
		result = append(result, record)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].StartedAt.Equal(result[j].StartedAt) {
			return result[i].AttemptID > result[j].AttemptID
		}
		return result[i].StartedAt.After(result[j].StartedAt)
	})
	if len(result) > q.Limit {
		result = result[:q.Limit]
	}
	return result, nil
}
func (r *memoryRepository) Purge(_ context.Context, _ Scope) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.generation++
	r.records = map[string]StoredRecord{}
	return nil
}
func (r *memoryRepository) Cleanup(_ context.Context, _ time.Time, _ int) (int, error) { return 0, nil }

func testScope() Scope {
	return Scope{OwnerID: "owner-one", CallerID: "owner-one", ConversationID: "web:owner-one", Domain: DomainPersonal, Private: true, Generation: 1}
}
func serviceContext(t *testing.T, repo *memoryRepository) (*Service, context.Context) {
	t.Helper()
	service, err := NewService(repo, newTestCipher(t), Options{Observe: true, Persist: true, Explain: true, FlushInterval: time.Millisecond, WriteTimeout: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	service.Start(ctx)
	t.Cleanup(func() {
		cancel()
		closeCtx, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		if closeErr := service.Close(closeCtx); closeErr != nil {
			t.Error(closeErr)
		}
	})
	bound, err := service.BindScope(ctx, testScope())
	if err != nil {
		t.Fatal(err)
	}
	return service, bound
}
func waitPersisted(t *testing.T, s *Service, count uint64) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if s.Stats().Persisted >= count {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("observations not persisted: %+v", s.Stats())
}

func TestLegacyCannotBecomeVerifiedSuccessFromNilOrText(t *testing.T) {
	result := DefaultResult(nil)
	if result.Outcome != OutcomeUnverified || result.Confirmed(VerifyResourceReadback) {
		t.Fatal("legacy result gained semantic proof")
	}
	for _, err := range []error{errors.New("private-token=https://secret.invalid?a=b"), context.DeadlineExceeded, context.Canceled} {
		r := DefaultResult(err)
		text := RenderResult(r, "ru")
		if strings.Contains(text, "private-token") || strings.Contains(text, "secret.invalid") || r.Confirmed(VerifyProtocolResponse) {
			t.Fatal("raw error or proof leaked")
		}
	}
	forged := Success(VerifyResourceReadback, "resource.readback-v1", time.Now())
	forged.CheckedAt = time.Time{}
	if Normalize(forged).Outcome != OutcomeUnverified {
		t.Fatal("incomplete proof accepted")
	}
}

func TestNarrowProtocolProofDoesNotProveMutationEffect(t *testing.T) {
	r := Success(VerifyProtocolResponse, "http.response-v1", time.Now())
	r.EffectKind = EffectRemoteWrite
	r.EffectState = EffectStateUnknown
	if r.Validate() != nil || !r.Confirmed(VerifyProtocolResponse) || r.Confirmed(VerifyResourceReadback) {
		t.Fatal("verification scopes collapsed")
	}
	r.VerificationScope = VerifyResourceReadback
	if r.Validate() == nil {
		t.Fatal("unknown external effect accepted as readback verified")
	}
}

func TestResultCloningAndPrivateDerivedEvidence(t *testing.T) {
	n := int64(401)
	r := Failure(CategoryAuthentication, "authentication_rejected", "auth")
	r.Facts = []Fact{{Key: "http_status", Number: &n, Visibility: VisibilityPrivate, Provenance: "private_output"}}
	clone := Normalize(r)
	*clone.Facts[0].Number = 500
	if *r.Facts[0].Number != 401 {
		t.Fatal("result alias survived clone")
	}
	projection := OwnerProjection(r)
	if len(projection.Facts) != 0 || projection.Cause != nil || strings.Contains(RenderResult(r, "ru"), "аутентификацию") {
		t.Fatal("private derived fact laundered into owner metadata")
	}
	r.Cause.Code = "secret-key-123"
	if Normalize(r).Cause != nil {
		t.Fatal("unreviewed cause code retained")
	}
}

func TestProjectionEncryptedScopedAndEpochFenced(t *testing.T) {
	repo := newMemoryRepository()
	service, ctx := serviceContext(t, repo)
	child, observation := Begin(ctx, FamilyLLM, "completion")
	result := Failure(CategoryAccountLimit, "insufficient_balance", "provider")
	result.DispatchState = Dispatched
	result.EffectKind = EffectNone
	result.EffectState = EffectStateNone
	finished := End(child, observation, result)
	waitPersisted(t, service, 2)
	repo.mu.Lock()
	record := repo.records[finished.AttemptID]
	repo.mu.Unlock()
	if strings.Contains(record.Ciphertext, "insufficient_balance") || strings.Contains(record.Ciphertext, "completion") {
		t.Fatal("plaintext diagnostic payload stored")
	}
	got, err := service.Get(ctx, testScope(), finished.AttemptID)
	if err != nil || got.Result.Cause.Code != "insufficient_balance" {
		t.Fatalf("missing own projection: %+v %v", got, err)
	}
	other := testScope()
	other.OwnerID = "other-owner"
	other.CallerID = "other-owner"
	if _, err := service.Get(ctx, other, finished.AttemptID); !errors.Is(err, ErrNotFound) {
		t.Fatal("cross-owner projection read")
	}
	if err := repo.Purge(ctx, testScope()); err != nil {
		t.Fatal(err)
	}
	if service.Observe(ctx, finished) {
		waitPersisted(t, service, 2)
	}
	if _, err := service.Get(ctx, testScope(), finished.AttemptID); !errors.Is(err, ErrNotFound) {
		t.Fatal("old epoch was resurrected")
	}
}

func TestCursorIsScopeBoundAndDoesNotSkipEqualTimestamps(t *testing.T) {
	repo := newMemoryRepository()
	service, ctx := serviceContext(t, repo)
	for i := 0; i < 3; i++ {
		child, o := Begin(ctx, FamilyLocal, "status")
		o.StartedAt = time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC)
		End(child, o, DefaultResult(nil))
	}
	waitPersisted(t, service, 6)
	seen := map[string]bool{}
	cursor := ""
	for i := 0; i < 3; i++ {
		page, err := service.List(ctx, testScope(), Query{Limit: 1}, cursor)
		if err != nil || len(page.Items) != 1 {
			t.Fatalf("invalid page: %+v %v", page, err)
		}
		id := page.Items[0].AttemptID
		if seen[id] {
			t.Fatal("duplicate cursor row")
		}
		seen[id] = true
		cursor = page.NextCursor
	}
	other := testScope()
	other.ConversationID = "web:other"
	if _, err := service.List(ctx, other, Query{Limit: 1}, cursor); !errors.Is(err, ErrInvalid) {
		t.Fatal("cross-scope cursor reused")
	}
}

func TestQueueAndFailedStorageStayBounded(t *testing.T) {
	repo := newMemoryRepository()
	repo.block = true
	service, err := NewService(repo, newTestCipher(t), Options{Observe: true, Persist: true, Explain: true, QueueCapacity: 2, QueueBytes: 16 << 10, BatchSize: 1, WriteTimeout: 10 * time.Millisecond, FlushInterval: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service.Start(ctx)
	ctx = WithService(WithScope(ctx, testScope()), service)
	for i := 0; i < 100; i++ {
		child, o := Begin(ctx, FamilyHTTP, "request")
		End(child, o, DefaultResult(nil))
	}
	stats := service.Stats()
	if stats.Queued > 2 || stats.QueueBytes > 16<<10 || stats.Dropped == 0 {
		t.Fatalf("queue escaped bounds: %+v", stats)
	}
	closeCtx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	if err := service.Close(closeCtx); err != nil {
		t.Fatal(err)
	}
	stats = service.Stats()
	if stats.Queued != 0 || stats.QueueBytes != 0 || stats.Dropped == 0 {
		t.Fatalf("shutdown did not bound loss: %+v", stats)
	}
}

func TestNoVaultNoHistoryAndFlagsAreIndependent(t *testing.T) {
	service, err := NewService(nil, nil, Options{Observe: true, Explain: true})
	if err != nil {
		t.Fatal(err)
	}
	text, err := service.Doctor(context.Background(), testScope(), "ru")
	if !errors.Is(err, ErrUnavailable) || !strings.Contains(text, "недоступна") {
		t.Fatal("no-vault mode pretends to retain history")
	}
	shadow, err := NewService(nil, nil, Options{Observe: true})
	if err != nil || shadow.ExplainEnabled() {
		t.Fatal("shadow enables new user responses")
	}
	if _, err := NewService(nil, nil, Options{Persist: true}); err == nil {
		t.Fatal("persistence enabled without authority/encryption")
	}
}

func TestDisablingWritesKeepsEncryptedHistoryReadable(t *testing.T) {
	repo := newMemoryRepository()
	service, ctx := serviceContext(t, repo)
	child, observation := Begin(ctx, FamilyLocal, "status")
	finished := End(child, observation, DefaultResult(nil))
	waitPersisted(t, service, 2)
	reader, err := NewService(repo, service.cipher, Options{Explain: true})
	if err != nil {
		t.Fatal(err)
	}
	bound, err := reader.BindScope(context.Background(), testScope())
	if err != nil {
		t.Fatal(err)
	}
	scope, ok := ScopeFrom(bound)
	if !ok {
		t.Fatal("history read did not capture epoch")
	}
	if _, err = reader.Get(bound, scope, finished.AttemptID); err != nil {
		t.Fatal("turning persist off hid existing authorized history", err)
	}
	if reader.Observe(bound, finished) {
		t.Fatal("disabled observer accepted new write")
	}
}

func TestCancelledInvocationRecordsTerminalOutcome(t *testing.T) {
	repo := newMemoryRepository()
	service, ctx := serviceContext(t, repo)
	request, cancel := context.WithCancel(ctx)
	child, observation := Begin(request, FamilyLocal, "status")
	cancel()
	finished := End(child, observation, DefaultResult(context.Canceled))
	waitPersisted(t, service, 2)
	read, err := service.Get(context.Background(), testScope(), finished.AttemptID)
	if err != nil || read.Lifecycle != LifecycleCancelled || read.Result.Outcome != OutcomeCancelled {
		t.Fatalf("cancelled terminal result lost: %+v %v", read, err)
	}
}
