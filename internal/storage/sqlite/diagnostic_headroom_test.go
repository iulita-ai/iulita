package sqlite

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
)

func waitDiagnosticHeadroom(t *testing.T, store *Store) *diagnosticHeadroomGuard {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if store.DiagnosticHeadroomStatus().Ready {
			return store.diagnosticHeadroom
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("initial headroom sample did not finish")
	return nil
}

func TestDiagnosticHeadroomCachedAdmissionLowErrorStaleAndRecovery(t *testing.T) {
	store, _, _, path := diagnosticFixture(t)
	var now atomic.Int64
	now.Store(time.Now().UnixNano())
	var free atomic.Uint64
	free.Store(DefaultDiagnosticMinFreeBytes)
	var failed atomic.Bool
	var calls atomic.Int32
	options := diagnosticHeadroomOptions{
		clock: func() time.Time { return time.Unix(0, now.Load()) }, interval: time.Hour, maxAge: 2 * time.Hour,
		probe: func(context.Context, string) (uint64, error) {
			calls.Add(1)
			if failed.Load() {
				return 0, errors.New("synthetic filesystem failure")
			}
			return free.Load(), nil
		},
	}
	if err := store.setDiagnosticHeadroom(context.Background(), path, DefaultDiagnosticMinFreeBytes, options); err != nil {
		t.Fatal(err)
	}
	guard := waitDiagnosticHeadroom(t, store)
	for i := 0; i < 1000; i++ {
		if err := store.CheckDiagnosticAdmission(context.Background()); err != nil {
			t.Fatal("threshold equality should admit", err)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("admission performed filesystem I/O", calls.Load())
	}
	free.Store(DefaultDiagnosticMinFreeBytes - 1)
	guard.sample()
	if err := store.CheckDiagnosticAdmission(context.Background()); !errors.Is(err, diagnostics.ErrCapacity) {
		t.Fatal("low headroom admitted optional work", err)
	}
	good := store.DiagnosticHeadroomStatus().LastGoodUnix
	now.Add(int64(time.Second))
	failed.Store(true)
	guard.sample()
	status := store.DiagnosticHeadroomStatus()
	if !status.ProbeFailed || status.Healthy || status.LastGoodUnix != good {
		t.Fatal("failed probe refreshed last-good evidence", status)
	}
	if err := store.CheckDiagnosticAdmission(context.Background()); !errors.Is(err, diagnostics.ErrUnavailable) {
		t.Fatal("filesystem error admitted optional work", err)
	}
	failed.Store(false)
	free.Store(DefaultDiagnosticMinFreeBytes + 1)
	guard.sample()
	if err := store.CheckDiagnosticAdmission(context.Background()); err != nil {
		t.Fatal("headroom did not recover", err)
	}
	before := calls.Load()
	now.Add(int64(2*time.Hour + time.Nanosecond))
	if err := store.CheckDiagnosticAdmission(context.Background()); !errors.Is(err, diagnostics.ErrUnavailable) || !store.DiagnosticHeadroomStatus().Stale || calls.Load() != before {
		t.Fatal("stale cached sample admitted or synchronously probed", err)
	}
	guard.sample()
	if err := store.CheckDiagnosticAdmission(context.Background()); err != nil {
		t.Fatal("fresh sample did not recover", err)
	}
	now.Add(-int64(time.Second))
	if err := store.CheckDiagnosticAdmission(context.Background()); !errors.Is(err, diagnostics.ErrUnavailable) {
		t.Fatal("backwards clock kept sample fresh", err)
	}
	if err := store.setDiagnosticHeadroom(context.Background(), path, DefaultDiagnosticMinFreeBytes+1, options); !errors.Is(err, diagnostics.ErrInvalid) {
		t.Fatal("live reconfiguration started another worker", err)
	}
}

func TestDiagnosticHeadroomLowSpacePreservesNativeWritesReadsAndControlSettlement(t *testing.T) {
	store, projection, scope, path := diagnosticFixture(t)
	controls := projection.(diagnostics.ControlRepository)
	var free atomic.Uint64
	free.Store(DefaultDiagnosticMinFreeBytes + 1)
	options := diagnosticHeadroomOptions{clock: time.Now, interval: time.Hour, maxAge: 2 * time.Hour, probe: func(context.Context, string) (uint64, error) { return free.Load(), nil }}
	if err := store.setDiagnosticHeadroom(context.Background(), path, DefaultDiagnosticMinFreeBytes, options); err != nil {
		t.Fatal(err)
	}
	guard := waitDiagnosticHeadroom(t, store)
	ctx := context.Background()
	observation := diagnosticRecord(t, scope)
	if err := saveDiagnosticBatch(ctx, projection, []diagnostics.StoredRecord{observation}); err != nil {
		t.Fatal(err)
	}
	control := diagnosticControl(t, scope)
	if err := createDiagnosticControlFixture(ctx, controls, control); err != nil {
		t.Fatal(err)
	}
	claimed := control
	claimed.Revision++
	claimed.RunID = uuid.NewString()
	if swapped, err := controls.CompareAndSwapControl(ctx, scope, control.ID, control.Revision, claimed); err != nil || !swapped {
		t.Fatal("could not seed preexisting claim", swapped, err)
	}
	unknown := diagnosticControl(t, scope)
	unknown.RunID = uuid.NewString()
	if err := createDiagnosticControlFixture(ctx, controls, unknown); err != nil {
		t.Fatal(err)
	}
	free.Store(DefaultDiagnosticMinFreeBytes - 1)
	guard.sample()
	if err := projection.SaveBatch(ctx, []diagnostics.StoredRecord{diagnosticRecord(t, scope)}); !errors.Is(err, diagnostics.ErrCapacity) {
		t.Fatal("low space persisted a new optional projection", err)
	}
	if err := controls.CreateControl(ctx, diagnosticControl(t, scope)); !errors.Is(err, diagnostics.ErrCapacity) {
		t.Fatal("low space created a new plan", err)
	}
	if _, err := projection.Get(ctx, scope, observation.AttemptID); err != nil {
		t.Fatal("headroom guard blocked history", err)
	}
	if err := store.SaveMessage(ctx, &domain.ChatMessage{ChatID: scope.ConversationID, UserID: scope.OwnerID, Role: domain.RoleUser, Content: "synthetic ordinary write"}); err != nil {
		t.Fatal("headroom guard changed native writes", err)
	}
	settled := claimed
	settled.Revision++
	settled.Terminal = true
	if swapped, err := controls.CompareAndSwapControl(ctx, scope, control.ID, claimed.Revision, settled); err != nil || !swapped {
		t.Fatal("low space blocked existing effect settlement", swapped, err)
	}
	if removed, err := projection.Cleanup(ctx, time.Now().Add(15*24*time.Hour), 100); err != nil || removed != 2 {
		t.Fatal("headroom guard blocked bounded cleanup", removed, err)
	}
	if got, err := controls.GetControl(ctx, scope, unknown.ID); err != nil || got.RunID != unknown.RunID || got.Terminal {
		t.Fatal("low-space cleanup erased unknown replay fence", got, err)
	}
}

func TestDiagnosticHeadroomUnknownCancellationAndBlockedProbeShutdownStayBounded(t *testing.T) {
	store, _, _, path := diagnosticFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	releaseProbe := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseProbe)
	options := diagnosticHeadroomOptions{clock: time.Now, interval: time.Hour, maxAge: 2 * time.Hour, probe: func(context.Context, string) (uint64, error) {
		close(entered)
		<-release // Model an operating-system Statfs that cannot honor cancellation.
		return DefaultDiagnosticMinFreeBytes + 1, nil
	}}
	if err := store.setDiagnosticHeadroom(ctx, path, DefaultDiagnosticMinFreeBytes, options); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("filesystem probe did not start")
	}
	if err := store.CheckDiagnosticAdmission(context.Background()); !errors.Is(err, diagnostics.ErrUnavailable) {
		t.Fatal("unknown first sample admitted work", err)
	}
	cancel()
	if err := store.CheckDiagnosticAdmission(context.Background()); !errors.Is(err, diagnostics.ErrUnavailable) || !store.DiagnosticHeadroomStatus().Stopped {
		t.Fatal("cancelled probe lifetime admitted cached work", err)
	}
	started := time.Now()
	closeErr := store.Close()
	elapsed := time.Since(started)
	releaseProbe()
	select {
	case <-store.diagnosticHeadroom.done:
	case <-time.After(time.Second):
		t.Fatal("released probe leaked its worker")
	}
	if closeErr != nil || elapsed > 500*time.Millisecond {
		t.Fatal("shutdown waited without bound for filesystem I/O", elapsed, closeErr)
	}
	if status := store.DiagnosticHeadroomStatus(); status.Ready || status.Healthy || !status.Stopped {
		t.Fatal("late filesystem completion reopened admission", status)
	}
	if err := store.SetDiagnosticHeadroom(context.Background(), path, DefaultDiagnosticMinFreeBytes); !errors.Is(err, diagnostics.ErrUnavailable) {
		t.Fatal("closed store started another probe", err)
	}
}

func TestDiagnosticHeadroomMemoryStoreSkipsFilesystemProbe(t *testing.T) {
	store, err := New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if e := store.Close(); e != nil {
			t.Error(e)
		}
	})
	var calls atomic.Int32
	options := diagnosticHeadroomOptions{clock: time.Now, interval: time.Hour, maxAge: 2 * time.Hour, probe: func(context.Context, string) (uint64, error) {
		calls.Add(1)
		return 0, errors.New("must not probe memory store")
	}}
	if err = store.setDiagnosticHeadroom(context.Background(), ":memory:", DefaultDiagnosticMinFreeBytes, options); err != nil {
		t.Fatal(err)
	}
	if status := store.DiagnosticHeadroomStatus(); status.Configured || status.Stopped {
		t.Fatal("memory store started a filesystem guard", status)
	}
	if err = store.CheckDiagnosticAdmission(context.Background()); err != nil || calls.Load() != 0 {
		t.Fatal("memory store performed filesystem I/O", err, calls.Load())
	}
}
