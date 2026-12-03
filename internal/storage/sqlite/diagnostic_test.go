package sqlite

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/driver/sqliteshim"
)

func diagnosticFixture(t *testing.T) (*Store, diagnostics.Repository, diagnostics.Scope, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "diagnostic.db")
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err = s.RunMigrations(context.Background()); err != nil {
		t.Fatal(err)
	}
	owner := uuid.NewString()
	if err = s.CreateUser(context.Background(), &domain.User{ID: owner, Username: owner, PasswordHash: "synthetic"}); err != nil {
		t.Fatal(err)
	}
	scope := diagnostics.Scope{OwnerID: owner, CallerID: owner, ConversationID: "web:" + owner, Domain: diagnostics.DomainPersonal, Generation: 1, Private: true}
	repository := s.DiagnosticRepository()
	return s, repository, scope, path
}

func diagnosticRecord(t *testing.T, scope diagnostics.Scope) diagnostics.StoredRecord {
	t.Helper()
	cipher, err := config.NewEncryptor(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	payload, err := cipher.Encrypt(`{"code":"insufficient_balance","sentinel":"PRIVATE_DIAGNOSTIC_SYNTHETIC_629183"}`)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	return diagnostics.StoredRecord{AttemptID: uuid.NewString(), RootID: uuid.NewString(), OperationID: uuid.NewString(), Scope: scope, Sequence: 1, StartedAt: now, ObservedAt: now, ExpiresAt: now.Add(14 * 24 * time.Hour), Ciphertext: payload}
}

// Race instrumentation can make an intentionally optional 50ms observation
// transaction yield. Fixtures may retry this idempotent LOCAL projection;
// shipping latency tests below never retry or relax the real 100ms ceiling.
func saveDiagnosticBatch(ctx context.Context, repo diagnostics.Repository, records []diagnostics.StoredRecord) error {
	for attempt := 0; ; attempt++ {
		err := repo.SaveBatch(ctx, records)
		if !diagnosticRaceInstrumentation || !errors.Is(err, diagnostics.ErrUnavailable) || attempt >= 4 {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestDiagnosticCiphertextOwnerScopeEpochAndDelete(t *testing.T) {
	s, repo, scope, path := diagnosticFixture(t)
	ctx := context.Background()
	record := diagnosticRecord(t, scope)
	if err := saveDiagnosticBatch(ctx, repo, []diagnostics.StoredRecord{record}); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Get(ctx, scope, record.AttemptID)
	if err != nil || got.Ciphertext != record.Ciphertext || got.ReservedBytes != int64(len(record.Ciphertext)+36*5+len(scope.ConversationID)+diagnosticRowOverhead) {
		t.Fatalf("stored record: %+v %v", got, err)
	}
	foreign := scope
	foreign.OwnerID = uuid.NewString()
	foreign.CallerID = foreign.OwnerID
	if err = s.CreateUser(ctx, &domain.User{ID: foreign.OwnerID, Username: foreign.OwnerID, PasswordHash: "synthetic"}); err != nil {
		t.Fatal(err)
	}
	for _, candidate := range []diagnostics.Scope{foreign, {OwnerID: scope.OwnerID, CallerID: foreign.OwnerID, ConversationID: scope.ConversationID, Domain: scope.Domain, Generation: 1, Private: true}, {OwnerID: scope.OwnerID, CallerID: scope.OwnerID, ConversationID: "foreign", Domain: scope.Domain, Generation: 1, Private: true}} {
		if _, err = repo.Get(ctx, candidate, record.AttemptID); err == nil {
			t.Fatal("foreign scope read")
		}
	}
	// Safe details never enter the database, WAL, or a consistent SQLite copy.
	backup := filepath.Join(filepath.Dir(path), "backup.db")
	if _, err = s.db.ExecContext(ctx, "VACUUM INTO ?", backup); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{path, path + "-wal", backup} {
		body, readErr := os.ReadFile(file)
		if readErr != nil && !os.IsNotExist(readErr) {
			t.Fatal(readErr)
		}
		if bytes.Contains(body, []byte("PRIVATE_DIAGNOSTIC_SYNTHETIC_629183")) || bytes.Contains(body, []byte("insufficient_balance")) {
			t.Fatalf("plaintext leaked into %s", filepath.Base(file))
		}
	}
	// Clear executes the epoch bump and erase in its canonical write transaction.
	if err = s.ClearHistory(ctx, scope.ConversationID); err != nil {
		t.Fatal(err)
	}
	if epoch, e := repo.Epoch(ctx, scope); e != nil || epoch != 2 {
		t.Fatalf("clear epoch: %d %v", epoch, e)
	}
	if err = saveDiagnosticBatch(ctx, repo, []diagnostics.StoredRecord{record}); !errors.Is(err, diagnostics.ErrStaleScope) {
		t.Fatalf("late pre-clear write: %v", err)
	}
	scope.Generation = 2
	fresh := diagnosticRecord(t, scope)
	if err = saveDiagnosticBatch(ctx, repo, []diagnostics.StoredRecord{fresh}); err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteUser(ctx, scope.OwnerID); err != nil {
		t.Fatal(err)
	}
	if err = saveDiagnosticBatch(ctx, repo, []diagnostics.StoredRecord{fresh}); !errors.Is(err, diagnostics.ErrStaleScope) {
		t.Fatalf("deleted owner revived: %v", err)
	}
	var rows int
	if err = s.db.NewRaw(`SELECT COUNT(*) FROM diagnostic_operations WHERE owner_id=?`, scope.OwnerID).Scan(ctx, &rows); err != nil || rows != 0 {
		t.Fatalf("owner erase: %d %v", rows, err)
	}
	if err = s.CreateUser(ctx, &domain.User{ID: scope.OwnerID, Username: scope.OwnerID, PasswordHash: "new"}); err != nil {
		t.Fatal(err)
	}
	if err = saveDiagnosticBatch(ctx, repo, []diagnostics.StoredRecord{fresh}); !errors.Is(err, diagnostics.ErrStaleScope) {
		t.Fatal("reused owner UUID revived queue")
	}
}

func TestDiagnosticStableAttemptPaginationAndMonotoneTerminal(t *testing.T) {
	s, repo, scope, _ := diagnosticFixture(t)
	ctx := context.Background()
	first := diagnosticRecord(t, scope)
	batch := []diagnostics.StoredRecord{first}
	for i := 0; i < 6; i++ {
		next := first
		next.AttemptID = uuid.NewString()
		batch = append(batch, next)
	}
	if err := saveDiagnosticBatch(ctx, repo, batch); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	query := diagnostics.Query{Limit: 2, Before: time.Now()}
	for {
		page, err := repo.List(ctx, scope, query)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		for _, row := range page {
			if seen[row.AttemptID] {
				t.Fatal("duplicate cursor row")
			}
			seen[row.AttemptID] = true
		}
		last := page[len(page)-1]
		query.AfterStartedAt = last.StartedAt
		query.AfterAttemptID = last.AttemptID
	}
	if len(seen) != len(batch) {
		t.Fatalf("lost attempts: %d != %d", len(seen), len(batch))
	}
	first.Sequence = 2
	first.Terminal = true
	first.ObservedAt = first.ObservedAt.Add(time.Millisecond)
	if err := saveDiagnosticBatch(ctx, repo, []diagnostics.StoredRecord{first}); err != nil {
		t.Fatal(err)
	}
	late := first
	late.Sequence = 3
	late.Terminal = false
	if err := saveDiagnosticBatch(ctx, repo, []diagnostics.StoredRecord{late}); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Get(ctx, scope, first.AttemptID)
	if err != nil || !got.Terminal || got.Sequence != 2 {
		t.Fatalf("late start overwrote terminal: %+v %v", got, err)
	}
	// Quota accounting is not controlled by an understated producer field.
	var actual, recorded int64
	if err = s.db.NewRaw(`SELECT SUM(reserved_bytes) FROM diagnostic_operations`).Scan(ctx, &actual); err != nil {
		t.Fatal(err)
	}
	if err = s.db.NewRaw(`SELECT bytes FROM diagnostic_usage WHERE scope_id='global'`).Scan(ctx, &recorded); err != nil || actual != recorded {
		t.Fatalf("quota accounting %d/%d: %v", actual, recorded, err)
	}
}

func TestDiagnosticPrivateRouteDeletionAndTransactionalClearRace(t *testing.T) {
	s, repo, scope, _ := diagnosticFixture(t)
	ctx := context.Background()
	deletion := domain.TelegramTopicDeletionScope{ConversationID: "tgconv:" + uuid.NewString(), OwnerID: scope.OwnerID, InstanceID: uuid.NewString(), BotID: 777, ChatID: 42, ThreadID: 9}
	if err := s.PutTelegramRoute(ctx, &domain.TelegramConversationRoute{ConversationID: deletion.ConversationID, OwnerID: deletion.OwnerID, InstanceID: deletion.InstanceID, BotID: deletion.BotID, ChatID: deletion.ChatID, ThreadID: deletion.ThreadID, Private: true}); err != nil {
		t.Fatal(err)
	}
	scope.ConversationID = deletion.ConversationID
	record := diagnosticRecord(t, scope)
	if err := saveDiagnosticBatch(ctx, repo, []diagnostics.StoredRecord{record}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginTelegramTopicDeletion(ctx, deletion, "manual_sync"); err != nil {
		t.Fatal(err)
	}
	if err := saveDiagnosticBatch(ctx, repo, []diagnostics.StoredRecord{record}); !errors.Is(err, diagnostics.ErrStaleScope) {
		t.Fatalf("topic tombstone allowed late flush: %v", err)
	}
	var n int
	if err := s.db.NewRaw(`SELECT COUNT(*) FROM diagnostic_operations WHERE conversation_id=?`, scope.ConversationID).Scan(ctx, &n); err != nil || n != 0 {
		t.Fatalf("topic erase %d: %v", n, err)
	}
	// Admission occurred before a canonical clear, while persistence executes
	// later. The flush must inspect the new epoch in its reserved transaction.
	scope.ConversationID = "web:" + scope.OwnerID
	queued := diagnosticRecord(t, scope)
	if epoch, err := repo.Epoch(ctx, scope); err != nil || epoch != 1 {
		t.Fatal(epoch, err)
	}
	if err := s.runWriteTransaction(ctx, func(ctx context.Context, tx bun.IDB) error {
		return invalidateDiagnosticConversation(ctx, tx, scope.ConversationID)
	}); err != nil {
		t.Fatal(err)
	}
	if err := saveDiagnosticBatch(ctx, repo, []diagnostics.StoredRecord{queued}); !errors.Is(err, diagnostics.ErrStaleScope) {
		t.Fatalf("pre-BEGIN epoch was trusted: %v", err)
	}
}

func TestDiagnosticMigrationIsAdditiveAndOrdinaryPoolUnchanged(t *testing.T) {
	s, repo, scope, path := diagnosticFixture(t)
	ctx := context.Background()
	if err := s.SaveMessage(ctx, &domain.ChatMessage{ChatID: scope.ConversationID, UserID: scope.OwnerID, Role: domain.RoleUser, Content: "legacy fixture remains"}); err != nil {
		t.Fatal(err)
	}
	if err := saveDiagnosticBatch(ctx, repo, []diagnostics.StoredRecord{diagnosticRecord(t, scope)}); err != nil {
		t.Fatal(err)
	}
	if err := s.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	// The old wire/query shape continues to read/write the same legacy schema;
	// new tables introduce no required columns or dependencies into that path.
	previous, err := sql.Open(sqliteshim.ShimName, "file:"+path+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer previous.Close()
	var content string
	if err = previous.QueryRowContext(ctx, `SELECT content FROM chat_messages WHERE chat_id=?`, scope.ConversationID).Scan(&content); err != nil || content != "legacy fixture remains" {
		t.Fatalf("legacy query changed: %q %v", content, err)
	}
	if _, err = previous.ExecContext(ctx, `UPDATE chat_messages SET content=? WHERE chat_id=?`, "previous binary writer", scope.ConversationID); err != nil {
		t.Fatal(err)
	}
	var timeout int
	if err = s.db.NewRaw(`PRAGMA busy_timeout`).Scan(ctx, &timeout); err != nil || timeout != 5000 {
		t.Fatalf("ordinary pragma mutated: %d %v", timeout, err)
	}
}

func TestDiagnosticValidationQuotaAndBoundedCleanup(t *testing.T) {
	s, repo, scope, _ := diagnosticFixture(t)
	ctx := context.Background()
	record := diagnosticRecord(t, scope)
	bad := record
	bad.Ciphertext = "raw private plaintext"
	if err := saveDiagnosticBatch(ctx, repo, []diagnostics.StoredRecord{bad}); !errors.Is(err, diagnostics.ErrInvalid) {
		t.Fatal("plaintext accepted")
	}
	if err := saveDiagnosticBatch(ctx, repo, make([]diagnostics.StoredRecord, 33)); !errors.Is(err, diagnostics.ErrInvalid) {
		t.Fatal("unbounded batch accepted")
	}
	// An actual full-owner fixture, created through SQL triggers, exercises the
	// admission counter without 10,000 individual test network/tool operations.
	_, err := s.db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<10000) INSERT INTO diagnostic_operations(attempt_id,owner_id,conversation_id,scope_key,generation,root_id,operation_id,sequence,started_at,observed_at,expires_at,ciphertext,reserved_bytes) SELECT printf('fixture-%d',i),?,?,?,1,?,?,1,1,1,1,?,? FROM n`, scope.OwnerID, scope.ConversationID, diagnosticScopeKey(scope), record.RootID, record.OperationID, record.Ciphertext, len(record.Ciphertext)+diagnosticRowOverhead)
	if err != nil {
		t.Fatal(err)
	}
	if err = saveDiagnosticBatch(ctx, repo, []diagnostics.StoredRecord{record}); !errors.Is(err, diagnostics.ErrCapacity) {
		t.Fatalf("full-owner admission: %v", err)
	}
	other := scope
	other.OwnerID = uuid.NewString()
	other.CallerID = other.OwnerID
	other.ConversationID = "web:" + other.OwnerID
	if err = s.CreateUser(ctx, &domain.User{ID: other.OwnerID, Username: other.OwnerID, PasswordHash: "synthetic"}); err != nil {
		t.Fatal(err)
	}
	if err = saveDiagnosticBatch(ctx, repo, []diagnostics.StoredRecord{diagnosticRecord(t, other)}); err != nil {
		t.Fatalf("owner cap blocked another owner: %v", err)
	}
	cleanupLimit := 100
	if diagnosticRaceInstrumentation {
		cleanupLimit = 10
	}
	count, err := repo.Cleanup(ctx, time.Now(), cleanupLimit)
	if err != nil || count != cleanupLimit {
		t.Fatalf("bounded cleanup: %d %v", count, err)
	}
	if _, err = repo.Cleanup(ctx, time.Now(), 101); !errors.Is(err, diagnostics.ErrInvalid) {
		t.Fatal("unbounded cleanup accepted")
	}
	var remaining int
	if err = s.db.NewRaw(`SELECT row_count FROM diagnostic_usage WHERE scope_id=?`, scope.OwnerID).Scan(ctx, &remaining); err != nil || remaining != 10000-cleanupLimit {
		t.Fatalf("cleanup quota update: %d %v", remaining, err)
	}
}

// TestDiagnosticLockProcess is an isolated shipping-driver lock holder. A pipe
// handshake establishes BEGIN completion; the parent explicitly releases it.
func TestDiagnosticLockProcess(t *testing.T) {
	path := os.Getenv("IULITA_DIAGNOSTIC_TEST_LOCK_DB")
	if path == "" {
		t.Skip("subprocess helper")
	}
	db, err := sql.Open(sqliteshim.ShimName, "file:"+path+"?mode=rw&_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err = conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	fmt.Println("DIAGNOSTIC_LOCK_READY")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	if _, err = conn.ExecContext(context.Background(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
}

func TestDiagnosticShippingDriverCrossProcessCancellationBound(t *testing.T) {
	if diagnosticRaceInstrumentation {
		t.Skip("100ms shipping gate is run CGO_ENABLED=0 without race instrumentation; concurrent CAS has separate race coverage")
	}
	s, repo, scope, path := diagnosticFixture(t)
	ctx := context.Background()
	var normal, diagnostic int
	if err := s.db.NewRaw("PRAGMA busy_timeout").Scan(ctx, &normal); err != nil {
		t.Fatal(err)
	}
	if err := s.diagnosticDB.NewRaw("PRAGMA busy_timeout").Scan(ctx, &diagnostic); err != nil {
		t.Fatal(err)
	}
	if normal != 5000 || diagnostic != 25 {
		t.Fatalf("ordinary/diagnostic busy handlers: %d/%d", normal, diagnostic)
	}
	processCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(processCtx, os.Args[0], "-test.run=^TestDiagnosticLockProcess$")
	cmd.Env = append(os.Environ(), "IULITA_DIAGNOSTIC_TEST_LOCK_DB="+path)
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	released := false
	defer func() {
		if !released {
			_ = input.Close()
			_ = cmd.Wait()
		}
	}()
	line, err := bufio.NewReader(output).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "DIAGNOSTIC_LOCK_READY" {
		t.Fatalf("lock handshake: %q %v %s", line, err, stderr.String())
	}
	for _, timeout := range []time.Duration{5 * time.Millisecond, 50 * time.Millisecond, 50 * time.Millisecond} {
		attemptCtx, done := context.WithTimeout(ctx, timeout)
		started := time.Now()
		err = repo.SaveBatch(attemptCtx, []diagnostics.StoredRecord{diagnosticRecord(t, scope)})
		elapsed := time.Since(started)
		done()
		if err == nil {
			t.Fatal("external writer was not fenced")
		}
		if elapsed > 100*time.Millisecond {
			t.Fatalf("O01: total reservation %s exceeds 100ms: %v", elapsed, err)
		}
		if !s.writeReservations.TryAcquire(1) {
			t.Fatal("reservation leaked after cancellation")
		}
		s.writeReservations.Release(1)
		t.Logf("shipping-driver external lock with %s context: total=%s", timeout, elapsed)
	}
	_, err = io.WriteString(input, "release\n")
	if err != nil {
		t.Fatal(err)
	}
	_ = input.Close()
	if err = cmd.Wait(); err != nil {
		t.Fatalf("lock helper: %v %s", err, stderr.String())
	}
	released = true
	if err = s.SaveMessage(ctx, &domain.ChatMessage{ChatID: scope.ConversationID, UserID: scope.OwnerID, Role: domain.RoleUser, Content: "synthetic normal write"}); err != nil {
		t.Fatal(err)
	}
	if err = saveDiagnosticBatch(ctx, repo, []diagnostics.StoredRecord{diagnosticRecord(t, scope)}); err != nil {
		t.Fatalf("diagnostic connection not reusable: %v", err)
	}
	// Cancellation after a real write rolls it back before releasing the pool.
	rollbackCtx, stop := context.WithCancel(ctx)
	err = s.diagnosticWrite(rollbackCtx, func(ctx context.Context, db bun.IDB) error {
		if _, e := db.ExecContext(ctx, `INSERT INTO diagnostic_scope_epochs(conversation_id,epoch) VALUES('rolled-back',1)`); e != nil {
			return e
		}
		stop()
		return ctx.Err()
	})
	if err == nil {
		t.Fatal("cancelled transaction committed")
	}
	var n int
	if err = s.db.NewRaw(`SELECT COUNT(*) FROM diagnostic_scope_epochs WHERE conversation_id='rolled-back'`).Scan(ctx, &n); err != nil || n != 0 {
		t.Fatalf("rollback did not settle: %d %v", n, err)
	}
}
