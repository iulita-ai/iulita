package channelmgr

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/iulita-ai/iulita/internal/channel/telegram"
	"go.uber.org/zap"
)

// trackedLocked includes pending identities for shutdown and credential changes.
// Callers hold m.mu. Routing must only use m.running.
func (m *Manager) trackedLocked() []*ManagedChannel {
	all := make([]*ManagedChannel, 0, len(m.running)+len(m.connecting))
	for _, mc := range m.running {
		all = append(all, mc)
	}
	for _, mc := range m.connecting {
		all = append(all, mc)
	}
	return all
}

// startTelegram retains synchronous first-attempt errors for bad configuration.
// A transient failure hands the same reservation to one background worker.
func (m *Manager) startTelegram(mc *ManagedChannel) error {
	id := mc.Instance.ID
	m.mu.Lock()
	if m.stopping || mc.runtimeContext.Err() != nil {
		m.mu.Unlock()
		mc.cancel()
		return context.Canceled
	}
	if m.running[id] != nil || m.connecting[id] != nil {
		m.mu.Unlock()
		mc.cancel()
		return fmt.Errorf("channel instance %s is already running", id)
	}
	m.connecting[id] = mc
	m.wg.Add(1)
	m.mu.Unlock()
	defer m.wg.Done()

	tg, err := m.createTelegramChannel(mc.runtimeContext, mc.Instance)
	if delay, retry := telegram.RetryableIdentityError(err); retry && mc.runtimeContext.Err() == nil {
		m.wg.Go(func() { m.retryTelegram(mc, err, delay) })
		return nil
	}
	return m.finishTelegramStart(mc, tg, err)
}

func (m *Manager) retryTelegram(mc *ManagedChannel, failure error, minimum time.Duration) {
	ctx := mc.runtimeContext
	for attempt := 0; ; attempt++ {
		delay := telegram.RetryDelay(attempt, minimum)
		m.logger.Warn("retrying Telegram identity check", zap.String("id", mc.Instance.ID),
			zap.Int("retry", attempt+1), zap.Duration("delay", delay), zap.Error(failure))
		select {
		case <-ctx.Done():
			m.abandonTelegram(mc)
			return
		case <-time.After(delay):
		}
		if ctx.Err() != nil {
			m.abandonTelegram(mc)
			return
		}
		tg, err := m.createTelegramChannel(ctx, mc.Instance)
		if next, retry := telegram.RetryableIdentityError(err); retry && ctx.Err() == nil {
			failure, minimum = err, next
			continue
		}
		if startErr := m.finishTelegramStart(mc, tg, err); startErr != nil {
			if !errors.Is(startErr, context.Canceled) {
				m.logger.Error("Telegram startup failed", zap.String("id", mc.Instance.ID), zap.Error(startErr))
			}
			return
		}
		m.logger.Info("Telegram reconnected", zap.String("id", mc.Instance.ID), zap.Int("retries", attempt+1))
		return
	}
}

func (m *Manager) abandonTelegram(mc *ManagedChannel) {
	m.mu.Lock()
	if m.connecting[mc.Instance.ID] == mc {
		delete(m.connecting, mc.Instance.ID)
	}
	m.mu.Unlock()
	mc.cancel()
	close(mc.done)
}

func (m *Manager) finishTelegramStart(mc *ManagedChannel, tg *telegram.Channel, err error) error {
	if err == nil {
		err = m.activateTelegram(mc, tg)
	}
	if err != nil {
		m.abandonTelegram(mc)
		return fmt.Errorf("creating telegram channel for %s: %w", mc.Instance.ID, err)
	}
	return nil
}

func (m *Manager) activateTelegram(mc *ManagedChannel, tg *telegram.Channel) error {
	if err := mc.runtimeContext.Err(); err != nil {
		return err
	}
	tg.SetInstanceID(mc.Instance.ID)
	tg.SetDiagnostics(m.diagnostics)
	tg.SetUserResolver(m.userResolver)
	tg.SetStore(m.store)
	tg.SetBusinessService(m.business)
	tg.SetBusinessPollRepository(m.businessPoll)
	tg.SetBusinessRuntimeGuard(m.BusinessGeneration)
	if err := tg.FenceBusinessRuntime(mc.runtimeContext); err != nil {
		return fmt.Errorf("fencing Telegram account runtime: %w", err)
	}
	if m.commandRegistrar != nil {
		m.commandRegistrar(tg)
	}
	if m.bookmarkSvc != nil {
		tg.SetBookmarkService(m.bookmarkSvc)
	}
	mc.tg = tg
	return m.activate(mc, tg.Start)
}
