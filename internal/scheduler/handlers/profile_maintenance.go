package handlers

import (
	"context"
	"time"

	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/scheduler"
)

// TaskTypeProfileMaintenance names the bounded profile worker.
const TaskTypeProfileMaintenance = "profile.maintenance"

// ProfileMaintenance runs an incremental migration and backfill step.
type ProfileMaintenance struct {
	Store interface{ ProfileMaintenance(context.Context) error }
}

// Type identifies the maintenance task.
func (h ProfileMaintenance) Type() string { return TaskTypeProfileMaintenance }

// Handle runs one bounded maintenance step.
func (h ProfileMaintenance) Handle(ctx context.Context, _ string) (string, error) {
	if err := h.Store.ProfileMaintenance(ctx); err != nil {
		return "", err
	}
	return `{"status":"completed"}`, nil
}

// ProfileMaintenanceJob schedules bounded work independently of startup.
func ProfileMaintenanceJob() scheduler.JobDefinition {
	return scheduler.JobDefinition{
		Name: "profile_maintenance", Interval: 15 * time.Second, Enabled: true,
		CreateTasks: func(context.Context) []domain.Task {
			return []domain.Task{{Type: TaskTypeProfileMaintenance, Payload: "{}", Capabilities: "storage",
				UniqueKey: TaskTypeProfileMaintenance, MaxAttempts: 2, DeleteAfterRun: true}}
		},
	}
}
