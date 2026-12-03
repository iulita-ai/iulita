package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

// Only the projection write boundary is exercised here. Encryption and owner
// fencing have their own repository/service tests.
type diagnosticAttemptRepository struct {
	diagnostics.Repository
	mu      sync.Mutex
	records []diagnostics.StoredRecord
}

func (*diagnosticAttemptRepository) Epoch(context.Context, diagnostics.Scope) (uint64, error) {
	return 1, nil
}
func (r *diagnosticAttemptRepository) SaveBatch(_ context.Context, records []diagnostics.StoredRecord) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = append(r.records, records...)
	return nil
}
func (*diagnosticAttemptRepository) Cleanup(context.Context, time.Time, int) (int, error) {
	return 0, nil
}

type diagnosticAttemptCipher struct{}

func (diagnosticAttemptCipher) Encrypt(value string) (string, error) {
	return base64.StdEncoding.EncodeToString([]byte(value)), nil
}
func (diagnosticAttemptCipher) Decrypt(value string) (string, error) {
	data, err := base64.StdEncoding.DecodeString(value)
	return string(data), err
}

func TestActualAttemptProjectionKeepsOneDiagnosticIdentityPerSend(t *testing.T) {
	repo := &diagnosticAttemptRepository{}
	service, err := diagnostics.NewService(repo, diagnosticAttemptCipher{}, diagnostics.Options{Observe: true, Persist: true, FlushInterval: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	service.Start(context.Background())
	t.Cleanup(func() { _ = service.Close(context.Background()) })
	ctx, err := service.BindScope(context.Background(), diagnostics.Scope{OwnerID: "owner", CallerID: "owner", ConversationID: "conversation", Domain: diagnostics.DomainPersonal, Private: true})
	if err != nil {
		t.Fatal(err)
	}
	var attempts []Attempt
	observer := NewObservingProvider(&retryFixture{}, AttemptMetadata{}, func(_ context.Context, attempt Attempt) { attempts = append(attempts, attempt) })
	provider := NewRetryProvider(observer, RetryConfig{MaxAttempts: 2, BaseDelay: time.Nanosecond, MaxDelay: time.Nanosecond})
	if _, err := provider.Complete(ctx, Request{}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for service.Stats().Persisted < 4 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if err := service.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 2 || len(repo.records) != 4 {
		t.Fatalf("actual sends or projection records lost: sends=%d records=%d stats=%+v", len(attempts), len(repo.records), service.Stats())
	}
	for i, attempt := range attempts {
		initial, terminal := repo.records[i*2], repo.records[i*2+1]
		if !initial.StartedAt.Equal(attempt.StartedAt) {
			t.Fatal("native receipt lost actual attempt start")
		}
		if initial.AttemptID != terminal.AttemptID || initial.AttemptID == attempt.AttemptID || initial.Sequence != 1 || terminal.Sequence != 2 || initial.Terminal || !terminal.Terminal || !initial.StartedAt.Equal(terminal.StartedAt) {
			t.Fatalf("orphan running projection or changed identity: initial=%+v terminal=%+v usage=%s", initial, terminal, attempt.AttemptID)
		}
		plain, err := (diagnosticAttemptCipher{}).Decrypt(terminal.Ciphertext)
		if err != nil {
			t.Fatal(err)
		}
		var observation diagnostics.Observation
		if err := json.Unmarshal([]byte(plain), &observation); err != nil {
			t.Fatal(err)
		}
		if observation.Result.UsageAttemptRef != attempt.AttemptID || attempt.Diagnostic == nil || attempt.Diagnostic.UsageAttemptRef != attempt.AttemptID {
			t.Fatal("diagnostic observation did not retain the usage attempt link")
		}
	}
}
