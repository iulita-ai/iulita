package assistant

import (
	"context"
	"strconv"

	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/storage"
)

// personalMemoryOwner checks transport identity separately from the account ID
// used for message bookkeeping and ordinary tools.
func (a *Assistant) personalMemoryOwner(ctx context.Context, msg channel.IncomingMessage) string {
	owner := a.verifiedPrivateOwner(ctx, msg)
	if owner == "" {
		return ""
	}
	if allowed, err := storage.PersonalMemoryOwner(ctx, a.store, owner); err != nil || !allowed {
		return ""
	}
	return owner
}

func (a *Assistant) verifiedPrivateOwner(ctx context.Context, msg channel.IncomingMessage) string {
	owner := msg.ResolvedUserID
	if !msg.ProvenPrivateRoute || owner == "" {
		return ""
	}
	switch msg.ChannelType {
	case "web":
		if msg.ChatID != "web:"+owner || msg.UserID != owner {
			return ""
		}
	case "telegram":
		binding, err := a.store.GetUserByChannel(ctx, "telegram", msg.UserID)
		if err != nil || binding == nil || binding.ID != owner {
			return ""
		}
		sender, err := strconv.ParseInt(msg.UserID, 10, 64)
		if err != nil || sender <= 0 {
			return ""
		}
		routes, ok := a.store.(interface {
			GetTelegramRoute(context.Context, string) (*domain.TelegramConversationRoute, error)
		})
		if !ok {
			return ""
		}
		route, err := routes.GetTelegramRoute(ctx, msg.ChatID)
		if err != nil {
			return ""
		}
		if route != nil {
			if !route.Private || route.OwnerID != owner || route.ChatID != sender || route.InstanceID != msg.ChannelInstanceID {
				return ""
			}
		} else if msg.ChatID != msg.UserID {
			return ""
		}
	default:
		return ""
	}
	return owner
}

func personalMemoryTool(name string) bool {
	switch name {
	case "remember", "recall", "forget", "directives", "list_insights", "promote_insight", "dismiss_insight", "session_search":
		return true
	default:
		return false
	}
}
