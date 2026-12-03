package diagnostics

import (
	"context"
	"time"
)

const (
	projectionMaxAge      = 5 * time.Second
	projectionMaxAttempts = 8
)

type queuedProjection struct {
	record   StoredRecord
	enqueued time.Time
	ready    time.Time
	attempts int
}

type projectionGroup struct {
	scope   Scope
	entries []queuedProjection
	chunk   int
}

type projectionPending struct {
	groups  []*projectionGroup
	byScope map[Scope]*projectionGroup
}

func (p *projectionPending) add(entry queuedProjection, batchSize int) {
	if p.byScope == nil {
		p.byScope = make(map[Scope]*projectionGroup)
	}
	group := p.byScope[entry.record.Scope]
	if group == nil {
		group = &projectionGroup{scope: entry.record.Scope, chunk: batchSize}
		p.byScope[group.scope] = group
		p.groups = append(p.groups, group)
	}
	group.entries = append(group.entries, entry)
	// Fill an initial batch immediately. A backed-off retry never becomes ready
	// merely because another observation arrived in the same scope.
	initial := 0
	for i := range group.entries {
		if group.entries[i].attempts == 0 {
			initial++
		}
	}
	if initial >= group.chunk {
		now := time.Now()
		for i := range group.entries {
			if group.entries[i].attempts == 0 {
				group.entries[i].ready = now
			}
		}
	}
}

func (s *Service) releaseProjection(entry queuedProjection, persisted bool) {
	s.bytes.Add(-entry.record.ReservedBytes)
	s.queued.Add(-1)
	if persisted {
		s.persisted.Add(1)
	} else {
		s.dropped.Add(1)
	}
}

func (p *projectionPending) take(s *Service, now time.Time, force bool) (*projectionGroup, []queuedProjection) {
	for examined := 0; examined < len(p.groups); examined++ {
		group := p.groups[0]
		copy(p.groups, p.groups[1:])
		p.groups[len(p.groups)-1] = group // round robin across exact scopes
		var selected []queuedProjection
		retained := group.entries[:0]
		for i := range group.entries {
			entry := group.entries[i]
			switch {
			case now.Sub(entry.enqueued) >= projectionMaxAge:
				s.retryExpired.Add(1)
				s.releaseProjection(entry, false)
			case len(selected) < group.chunk && (force || !entry.ready.After(now)):
				selected = append(selected, entry)
			default:
				retained = append(retained, entry)
			}
		}
		clear(group.entries[len(retained):])
		group.entries = retained
		if cap(group.entries) > 2*len(group.entries) {
			compact := make([]queuedProjection, len(group.entries))
			copy(compact, group.entries)
			group.entries = compact
		}
		if len(selected) > 0 {
			return group, selected
		}
	}
	return nil, nil
}

func (p *projectionPending) compact() {
	groups := p.groups[:0]
	for _, group := range p.groups {
		if len(group.entries) == 0 {
			delete(p.byScope, group.scope)
		} else {
			groups = append(groups, group)
		}
	}
	clear(p.groups[len(groups):])
	p.groups = groups
}

func (p *projectionPending) delay() time.Duration {
	now := time.Now()
	delay := time.Hour
	for _, group := range p.groups {
		for i := range group.entries {
			entry := &group.entries[i]
			delay = min(delay, entry.ready.Sub(now), entry.enqueued.Add(projectionMaxAge).Sub(now))
		}
	}
	return max(delay, time.Nanosecond)
}

func (s *Service) drainProjectionQueue(p *projectionPending) {
	for {
		select {
		case entry := <-s.queue:
			p.add(entry, s.options.BatchSize)
		default:
			return
		}
	}
}

func (s *Service) run(ctx context.Context) {
	defer close(s.done)
	pending := new(projectionPending)
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		// Stop takes precedence over both ready retries and newly queued work.
		if ctx.Err() != nil || s.closed.Load() {
			s.stopProjection(pending)
			return
		}
		s.drainProjectionQueue(pending)
		group, entries := pending.take(s, time.Now(), false)
		if len(entries) > 0 {
			s.writeProjection(group, entries, false)
			pending.compact()
			continue
		}
		pending.compact()
		timer.Reset(pending.delay())
		select {
		case entry := <-s.queue:
			pending.add(entry, s.options.BatchSize)
		case <-timer.C:
		case <-ctx.Done():
			s.stopProjection(pending)
			return
		case <-s.stop:
			s.stopProjection(pending)
			return
		}
	}
}

func (s *Service) stopProjection(pending *projectionPending) {
	// Close admission before draining so every reservation has one terminal
	// release. Shutdown performs at most one bounded best-effort attempt.
	s.enqueueMu.Lock()
	s.closed.Store(true)
	s.enqueueMu.Unlock()
	s.drainProjectionQueue(pending)
	group, entries := pending.take(s, time.Now(), true)
	if len(entries) > 0 {
		s.writeProjection(group, entries, true)
	}
	for _, group := range pending.groups {
		for i := range group.entries {
			s.releaseProjection(group.entries[i], false)
		}
	}
}

func (s *Service) writeProjection(group *projectionGroup, entries []queuedProjection, closing bool) {
	batch := make([]StoredRecord, len(entries))
	retry := false
	for i := range entries {
		retry = retry || entries[i].attempts > 0
		entries[i].attempts++
		batch[i] = entries[i].record
	}
	if retry {
		s.retryAttempts.Add(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.options.WriteTimeout)
	started := time.Now()
	err := s.repo.SaveBatch(ctx, batch)
	cancel()
	elapsedNanos := time.Since(started).Nanoseconds()
	if elapsedNanos > 0 {
		s.writeLatencyNanos.Add(uint64(elapsedNanos))
	}
	s.writeLatencyCount.Add(1)
	if err == nil {
		s.lastFlushUnixNano.Store(s.now().UnixNano())
		for i := range entries {
			s.releaseProjection(entries[i], true)
		}
		return
	}
	kind, retryable := s.recordWriteFailure(err)
	if kind == ProjectionDeadline && group.chunk > 1 {
		group.chunk = max(1, min(group.chunk, len(entries))/2)
		s.adaptiveSplits.Add(1)
	}
	now := time.Now()
	for i := range entries {
		entry := entries[i]
		switch {
		case !retryable || closing:
			s.releaseProjection(entry, false)
		case entry.attempts >= projectionMaxAttempts:
			s.retryExhausted.Add(1)
			s.releaseProjection(entry, false)
		case now.Sub(entry.enqueued) >= projectionMaxAge:
			s.retryExpired.Add(1)
			s.releaseProjection(entry, false)
		default:
			entry.ready = now.Add(projectionBackoff(entry.attempts))
			// Failed chunks move behind later observations, including the same scope.
			group.entries = append(group.entries, entry)
		}
	}
}

func projectionBackoff(attempt int) time.Duration {
	return min(25*time.Millisecond*time.Duration(1<<min(attempt-1, 6)), time.Second)
}
