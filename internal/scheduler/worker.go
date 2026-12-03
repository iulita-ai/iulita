package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"

	"go.uber.org/zap"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/eventbus"
	"github.com/iulita-ai/iulita/internal/storage"
)

// WorkerConfig configures a worker instance.
type WorkerConfig struct {
	Capabilities []string
	Concurrency  int
	PollInterval time.Duration
}

// Worker claims and executes tasks from the queue.
type Worker struct {
	diagnostics  *diagnostics.Service
	id           string
	store        storage.Repository
	handlers     map[string]TaskHandler
	capabilities []string
	concurrency  int
	pollInterval time.Duration
	bus          *eventbus.Bus
	logger       *zap.Logger
}

// NewWorker creates a new task worker.
func NewWorker(store storage.Repository, cfg WorkerConfig, logger *zap.Logger) *Worker {
	hostname, _ := os.Hostname()
	id := fmt.Sprintf("%s-%d", hostname, os.Getpid())

	concurrency := cfg.Concurrency
	if concurrency <= 0 {
		concurrency = 2
	}

	pollInterval := cfg.PollInterval
	if pollInterval <= 0 {
		pollInterval = 5 * time.Second
	}

	return &Worker{
		id:           id,
		store:        store,
		handlers:     make(map[string]TaskHandler),
		capabilities: cfg.Capabilities,
		concurrency:  concurrency,
		pollInterval: pollInterval,
		logger:       logger,
	}
}

// SetEventBus attaches an event bus for publishing task lifecycle events.
func (w *Worker) SetEventBus(bus *eventbus.Bus) {
	w.bus = bus
}

// Register adds a task handler to the worker.
func (w *Worker) Register(h TaskHandler) {
	w.handlers[h.Type()] = h
}

// Start runs the worker poll loop. Blocks until ctx is cancelled.
func (w *Worker) Start(ctx context.Context) error {
	w.logger.Info("worker started",
		zap.String("id", w.id),
		zap.Strings("capabilities", w.capabilities),
		zap.Int("concurrency", w.concurrency),
		zap.Int("handlers", len(w.handlers)),
	)

	// Semaphore for concurrency control.
	sem := make(chan struct{}, w.concurrency)

	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			// Drain semaphore to wait for in-flight tasks.
			for i := 0; i < w.concurrency; i++ {
				sem <- struct{}{}
			}
			return ctx.Err()
		case <-ticker.C:
			// Try to claim tasks up to available concurrency slots.
			for {
				select {
				case sem <- struct{}{}:
					// Got a slot, try to claim.
					task, err := w.store.ClaimTask(ctx, w.id, w.capabilities)
					if err != nil {
						w.logger.Error("failed to claim task", zap.Error(err))
						<-sem
						goto nextTick
					}
					if task == nil {
						<-sem // no task available
						goto nextTick
					}

					go func() {
						defer func() { <-sem }()
						w.executeTask(ctx, task)
					}()
				default:
					goto nextTick // all slots busy
				}
			}
		nextTick:
		}
	}
}

// extractChatID best-effort extracts chat_id from a JSON task payload.
func extractChatID(payload string) string {
	var p struct {
		ChatID string `json:"chat_id"`
	}
	_ = json.Unmarshal([]byte(payload), &p)
	return p.ChatID
}

func (w *Worker) executeTask(ctx context.Context, task *domain.Task) {
	ctx, observation := w.beginDiagnosticTask(ctx, task)
	diagnosticResult := diagnostics.DefaultResult(nil)
	defer func() {
		if observation.AttemptID != "" {
			if task.ID > 0 {
				diagnosticResult.NativeRef = &diagnostics.NativeRef{Kind: "task", ID: strconv.FormatInt(task.ID, 10)}
			}
			diagnostics.End(context.WithoutCancel(ctx), observation, diagnosticResult)
		}
	}()
	handler, ok := w.handlers[task.Type]
	if !ok {
		w.logger.Error("no handler for task type",
			zap.String("type", task.Type),
			zap.Int64("task_id", task.ID))
		_ = w.store.FailTask(ctx, task.ID, fmt.Sprintf("no handler for type %q", task.Type))
		return
	}

	// Mark as running.
	if err := w.store.StartTask(ctx, task.ID, w.id); err != nil {
		w.logger.Error("failed to start task",
			zap.Int64("task_id", task.ID), zap.Error(err))
		return
	}

	// SQLite supplies durable cancellation authority. Keep the monitor lifetime
	// bounded by this handler; failures to establish authority stop execution.
	guard, guarded := w.store.(interface {
		TaskStillRunnable(context.Context, int64) (bool, error)
	})
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	monitorDone := make(chan struct{})
	defer close(monitorDone)
	if guarded {
		runnable, e := guard.TaskStillRunnable(runCtx, task.ID)
		if e != nil {
			if failErr := w.store.FailTask(ctx, task.ID, "unable to verify task authority"); failErr != nil {
				w.logger.Error("failed to persist task authority failure", zap.Int64("task_id", task.ID), zap.Error(failErr))
			}
			return
		}
		if !runnable {
			return
		}
		go func() {
			tick := time.NewTicker(100 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-monitorDone:
					return
				case <-runCtx.Done():
					return
				case <-tick.C:
					checkCtx, cancel := context.WithTimeout(runCtx, time.Second)
					runnable, e := guard.TaskStillRunnable(checkCtx, task.ID)
					cancel()
					if e != nil || !runnable {
						cancelRun()
						return
					}
				}
			}
		}()
	}
	w.logger.Info("executing task",
		zap.Int64("task_id", task.ID),
		zap.String("type", task.Type),
		zap.Int("attempt", task.Attempts+1))

	// Carry the task ID so long-running handlers can heartbeat via TouchTask and
	// detect a stale-reclaim of their own task.
	result, err := handler.Handle(WithTaskID(runCtx, task.ID), task.Payload)
	diagnosticResult = diagnostics.DefaultResult(err)

	// Persist the terminal task transition with a detached context so a shutdown
	// (ctx already canceled) still records failed/done instead of leaving the task
	// stuck as running until the next stale-reclaim.
	termCtx, cancelTerm := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelTerm()

	if guarded {
		runnable, e := guard.TaskStillRunnable(termCtx, task.ID)
		if e != nil {
			if failErr := w.store.FailTask(termCtx, task.ID, "unable to verify task authority"); failErr != nil {
				w.logger.Error("failed to persist task authority failure", zap.Int64("task_id", task.ID), zap.Error(failErr))
			}
			return
		}
		if !runnable {
			return
		} // no stale results/events after deletion
	}
	if err != nil {
		w.logger.Error("task failed",
			zap.Int64("task_id", task.ID),
			zap.String("type", task.Type),
			zap.Error(err))
		if ferr := w.store.FailTask(termCtx, task.ID, err.Error()); ferr != nil {
			w.logger.Error("failed to mark task failed",
				zap.Int64("task_id", task.ID), zap.Error(ferr))
			return
		}
		if w.bus != nil {
			w.bus.Publish(termCtx, eventbus.Event{
				Type: eventbus.TaskFailed,
				Payload: eventbus.TaskFailedPayload{
					TaskID:   task.ID,
					TaskType: task.Type,
					ChatID:   extractChatID(task.Payload),
					Error:    err.Error(),
					Attempt:  task.Attempts + 1,
				},
			})
		}
		return
	}

	if err := w.store.CompleteTask(termCtx, task.ID, result); err != nil {
		w.logger.Error("failed to complete task",
			zap.Int64("task_id", task.ID), zap.Error(err))
		return
	}

	w.logger.Info("task completed",
		zap.Int64("task_id", task.ID),
		zap.String("type", task.Type))

	if w.bus != nil {
		w.bus.Publish(termCtx, eventbus.Event{
			Type: eventbus.TaskCompleted,
			Payload: eventbus.TaskCompletedPayload{
				TaskID:   task.ID,
				TaskType: task.Type,
				ChatID:   extractChatID(task.Payload),
				Result:   result,
			},
		})
	}
}
