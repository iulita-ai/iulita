package scheduler

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
)

// SetDiagnostics attaches local task observation before the worker starts.
func (w *Worker) SetDiagnostics(service *diagnostics.Service) { w.diagnostics = service }

func (w *Worker) beginDiagnosticTask(ctx context.Context, task *domain.Task) (context.Context, diagnostics.Observation) {
	if w.diagnostics == nil || !w.diagnostics.ObserveEnabled() {
		return ctx, diagnostics.Observation{}
	}
	ctx = diagnostics.WithService(ctx, w.diagnostics)
	var payload struct {
		Owner    string `json:"user_id"`
		Chat     string `json:"chat_id"`
		Delivery string `json:"delivery_chat_id"`
	}
	if json.Unmarshal([]byte(task.Payload), &payload) != nil {
		return ctx, diagnostics.Observation{}
	}
	if payload.Chat == "" {
		payload.Chat = payload.Delivery
	}
	owner, private := payload.Owner, false
	if routes, ok := w.store.(interface {
		GetTelegramRoute(context.Context, string) (*domain.TelegramConversationRoute, error)
	}); ok {
		if route, err := routes.GetTelegramRoute(ctx, payload.Chat); err == nil && route != nil && route.Private && (owner == "" || owner == route.OwnerID) {
			owner, private = route.OwnerID, true
		}
	}
	if strings.HasPrefix(payload.Chat, "web:") && owner != "" && payload.Chat == "web:"+owner {
		private = true
	}
	if strings.HasPrefix(payload.Chat, "slack:D") {
		if instance, err := w.store.GetChannelInstanceIDByChat(ctx, payload.Chat); err == nil {
			if route, routeErr := w.store.GetSlackRoute(ctx, instance, payload.Chat); routeErr == nil && route != nil && strings.HasPrefix(route.ChannelID, "D") && route.ThreadTS == "" {
				if user, userErr := w.store.GetUserByChannel(ctx, "slack", route.SlackUserID); userErr == nil && user != nil && (owner == "" || owner == user.ID) {
					owner, private = user.ID, true
				}
			}
		}
	}
	if !private || owner == "" {
		w.diagnostics.ObserveAggregate(diagnostics.FamilyScheduler, diagnostics.CategoryPolicy)
		return ctx, diagnostics.Observation{}
	}
	bound, err := w.diagnostics.BindScope(ctx, diagnostics.Scope{OwnerID: owner, CallerID: owner, ConversationID: payload.Chat, Domain: diagnostics.DomainPersonal, Private: true})
	if err != nil {
		w.diagnostics.ObserveAggregate(diagnostics.FamilyScheduler, diagnostics.CategoryLocalResource)
	}
	bound = diagnostics.WithTrace(bound, diagnostics.Trace{Source: "scheduler"})
	return diagnostics.Begin(bound, diagnostics.FamilyScheduler, "task")
}
