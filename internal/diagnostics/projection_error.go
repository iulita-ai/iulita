package diagnostics

import (
	"context"
	"errors"
	"sort"
)

// ProjectionFailureKind is a closed storage failure classification, never a provider message.
type ProjectionFailureKind string

// ProjectionWriterBusy and related kinds distinguish retryable contention from permanent denials.
const (
	ProjectionWriterBusy      ProjectionFailureKind = "writer_busy"
	ProjectionSQLiteBusy      ProjectionFailureKind = "sqlite_busy_locked"
	ProjectionDeadline        ProjectionFailureKind = "attempt_deadline"
	ProjectionStaleScope      ProjectionFailureKind = "stale_scope"
	ProjectionCapacity        ProjectionFailureKind = "capacity"
	ProjectionInvalid         ProjectionFailureKind = "invalid_record"
	ProjectionCanceled        ProjectionFailureKind = "canceled"
	ProjectionStorageFull     ProjectionFailureKind = "storage_full"
	ProjectionStorageReadonly ProjectionFailureKind = "storage_readonly"
	ProjectionStorageCorrupt  ProjectionFailureKind = "storage_corrupt"
	ProjectionUnavailable     ProjectionFailureKind = "unavailable"
)

// ValidProjectionFailureKind reports whether a metric label belongs to the reviewed finite set.
func ValidProjectionFailureKind(kind ProjectionFailureKind) bool {
	switch kind {
	case ProjectionWriterBusy, ProjectionSQLiteBusy, ProjectionDeadline, ProjectionStaleScope, ProjectionCapacity, ProjectionInvalid, ProjectionCanceled, ProjectionStorageFull, ProjectionStorageReadonly, ProjectionStorageCorrupt, ProjectionUnavailable:
		return true
	default:
		return false
	}
}

type projectionWriteError struct{ kind ProjectionFailureKind }

func (e projectionWriteError) Error() string { return "diagnostic projection write: " + string(e.kind) }
func (e projectionWriteError) Unwrap() error { return ErrUnavailable }

// NewProjectionWriteError discards upstream error text and preserves ErrUnavailable compatibility.
// Only owning storage adapters should mark their bounded writer attempts retryable.
func NewProjectionWriteError(kind ProjectionFailureKind) error {
	if !ValidProjectionFailureKind(kind) {
		kind = ProjectionUnavailable
	}
	return projectionWriteError{kind: kind}
}

// ProjectionFailureOf returns a safe finite reason and whether an exact projection upsert may retry.
// Generic unavailability never authorizes a retry, including unavailable headroom checks.
func ProjectionFailureOf(err error) (ProjectionFailureKind, bool) {
	switch {
	case errors.Is(err, ErrStaleScope):
		return ProjectionStaleScope, false
	case errors.Is(err, ErrCapacity):
		return ProjectionCapacity, false
	case errors.Is(err, ErrInvalid):
		return ProjectionInvalid, false
	case errors.Is(err, context.Canceled):
		return ProjectionCanceled, false
	}
	var typed projectionWriteError
	if errors.As(err, &typed) {
		return typed.kind, typed.kind == ProjectionWriterBusy || typed.kind == ProjectionSQLiteBusy || typed.kind == ProjectionDeadline
	}
	return ProjectionUnavailable, false
}

// WriteFailureCount counts only reviewed projection failure kinds, without scope or SQL labels.
type WriteFailureCount struct {
	Kind  ProjectionFailureKind `json:"kind"`
	Count uint64                `json:"count"`
}

func (s *Service) recordWriteFailure(err error) (ProjectionFailureKind, bool) {
	kind, retryable := ProjectionFailureOf(err)
	s.writeFailures.Add(1)
	s.aggregateMu.Lock()
	if s.writeFailureKinds == nil {
		s.writeFailureKinds = make(map[ProjectionFailureKind]uint64)
	}
	s.writeFailureKinds[kind]++
	s.aggregateMu.Unlock()
	return kind, retryable
}

func (s *Service) writeFailureSnapshot() []WriteFailureCount {
	s.aggregateMu.Lock()
	defer s.aggregateMu.Unlock()
	result := make([]WriteFailureCount, 0, len(s.writeFailureKinds))
	for kind, count := range s.writeFailureKinds {
		result = append(result, WriteFailureCount{Kind: kind, Count: count})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Kind < result[j].Kind })
	return result
}
