package sqlite

import (
	"context"
	"path/filepath"
	"sync"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

// DefaultDiagnosticMinFreeBytes is an admission reserve policy, not a measured
// volume requirement or a physical SQLite/WAL hard cap.
const DefaultDiagnosticMinFreeBytes uint64 = 256 << 20

type diagnosticHeadroomOptions struct {
	probe    func(context.Context, string) (uint64, error)
	clock    func() time.Time
	interval time.Duration
	maxAge   time.Duration
}

type diagnosticHeadroomGuard struct {
	mu        sync.RWMutex
	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	path      string
	minimum   uint64
	options   diagnosticHeadroomOptions
	ready     bool
	failed    bool
	available uint64
	lastProbe time.Time
	lastGood  time.Time
}

// DiagnosticHeadroomStatus contains finite process metadata, never a path,
// owner or filesystem error text. Admission is healthy only while a successful
// sample is fresh and the probe's lifetime is still active.
type DiagnosticHeadroomStatus struct {
	Configured     bool   `json:"configured"`
	Ready          bool   `json:"ready"`
	Healthy        bool   `json:"healthy"`
	Stale          bool   `json:"stale"`
	ProbeFailed    bool   `json:"probe_failed"`
	Stopped        bool   `json:"stopped"`
	AvailableBytes uint64 `json:"available_bytes"`
	MinimumBytes   uint64 `json:"minimum_bytes"`
	LastProbeUnix  int64  `json:"last_probe_unix"`
	LastGoodUnix   int64  `json:"last_good_unix"`
}

// SetDiagnosticHeadroom installs one local filesystem probe before diagnostic
// workers start. Initial/error/stale samples deny optional durable work. The
// probe never runs in admission, a SQL transaction or an ordinary native write.
func (s *Store) SetDiagnosticHeadroom(ctx context.Context, path string, minFreeBytes uint64) error {
	return s.setDiagnosticHeadroom(ctx, path, minFreeBytes, diagnosticHeadroomOptions{
		probe: diagnosticFilesystemAvailable, clock: time.Now, interval: 15 * time.Second, maxAge: 45 * time.Second,
	})
}

func (s *Store) setDiagnosticHeadroom(ctx context.Context, path string, minimum uint64, options diagnosticHeadroomOptions) error {
	if ctx == nil || minimum == 0 || path == "" || options.probe == nil || options.clock == nil || options.interval <= 0 || options.maxAge < options.interval {
		return diagnostics.ErrInvalid
	}
	resolved, err := filepath.Abs(path)
	if err != nil {
		return diagnostics.ErrInvalid
	}
	s.diagnosticHeadroomMu.Lock()
	defer s.diagnosticHeadroomMu.Unlock()
	if s.diagnosticClosed {
		return diagnostics.ErrUnavailable
	}
	if s.diagnosticMemory {
		return nil
	}
	if s.diagnosticHeadroom != nil {
		if s.diagnosticHeadroom.path == resolved && s.diagnosticHeadroom.minimum == minimum {
			return nil
		}
		return diagnostics.ErrInvalid // changing the startup policy requires restart.
	}
	lifetime, cancel := context.WithCancel(ctx)
	guard := &diagnosticHeadroomGuard{ctx: lifetime, cancel: cancel, done: make(chan struct{}), path: resolved, minimum: minimum, options: options}
	s.diagnosticHeadroom = guard
	go guard.run()
	return nil
}

func (g *diagnosticHeadroomGuard) run() {
	defer close(g.done)
	ticker := time.NewTicker(g.options.interval)
	defer ticker.Stop()
	for {
		if g.ctx.Err() != nil {
			return
		}
		g.sample()
		select {
		case <-g.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (g *diagnosticHeadroomGuard) sample() {
	available, err := g.options.probe(g.ctx, g.path)
	completed := g.options.clock()
	g.mu.Lock()
	defer g.mu.Unlock()
	// A late syscall completion after shutdown must never reopen admission.
	if g.ctx.Err() != nil {
		return
	}
	g.lastProbe = completed
	g.failed = err != nil
	if err == nil {
		g.ready, g.available, g.lastGood = true, available, completed
	}
}

func (g *diagnosticHeadroomGuard) status() DiagnosticHeadroomStatus {
	g.mu.RLock()
	defer g.mu.RUnlock()
	now := g.options.clock()
	stale := !g.ready || now.Before(g.lastGood) || now.Sub(g.lastGood) > g.options.maxAge
	stopped := g.ctx.Err() != nil
	status := DiagnosticHeadroomStatus{Configured: true, Ready: g.ready, Stale: stale, ProbeFailed: g.failed, Stopped: stopped, AvailableBytes: g.available, MinimumBytes: g.minimum}
	if !g.lastProbe.IsZero() {
		status.LastProbeUnix = g.lastProbe.Unix()
	}
	if !g.lastGood.IsZero() {
		status.LastGoodUnix = g.lastGood.Unix()
	}
	status.Healthy = !stale && !stopped && !g.failed && g.available >= g.minimum
	return status
}

// DiagnosticHeadroomStatus returns the cache without filesystem I/O.
func (s *Store) DiagnosticHeadroomStatus() DiagnosticHeadroomStatus {
	s.diagnosticHeadroomMu.RLock()
	guard := s.diagnosticHeadroom
	closed := s.diagnosticClosed
	s.diagnosticHeadroomMu.RUnlock()
	if guard == nil {
		return DiagnosticHeadroomStatus{Stopped: closed}
	}
	return guard.status()
}

// CheckDiagnosticAdmission is the optional plan/projection predispatch fence.
// Existing control CAS, status, cancellation, cleanup and native writes do not
// use this gate; stopping new optional work must not erase existing authority.
func (s *Store) CheckDiagnosticAdmission(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	status := s.DiagnosticHeadroomStatus()
	if status.Stopped {
		return diagnostics.ErrUnavailable
	}
	if !status.Configured {
		return nil
	}
	if !status.Ready || status.Stale || status.ProbeFailed {
		return diagnostics.ErrUnavailable
	}
	if !status.Healthy {
		return diagnostics.ErrCapacity
	}
	return nil
}

// CheckDiagnosticAdmission exposes the cache-only optional admission contract.
func (r *diagnosticRepository) CheckDiagnosticAdmission(ctx context.Context) error {
	return r.store.CheckDiagnosticAdmission(ctx)
}

func (s *Store) closeDiagnosticHeadroom() {
	s.diagnosticHeadroomMu.Lock()
	s.diagnosticClosed = true
	guard := s.diagnosticHeadroom
	if guard != nil {
		guard.cancel()
	}
	s.diagnosticHeadroomMu.Unlock()
	if guard == nil {
		return
	}
	// Statfs itself is not cancelable. Keep exactly one probe, bound shutdown,
	// and allow a late return to touch only its private guard (never the DB).
	timer := time.NewTimer(100 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-guard.done:
	case <-timer.C:
	}
}
