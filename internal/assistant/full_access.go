package assistant

import (
	"context"

	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/interact"
)

type telegramAccessReader interface {
	TelegramFullAccess(context.Context, string, string) (bool, int64, error)
}

// The transport captures the revision before queueing. Rechecking it prevents
// a later activation from approving earlier messages or a revoked SSH chain.
func (a *Assistant) withTelegramFullAccess(ctx context.Context, msg channel.IncomingMessage) context.Context {
	store, ok := a.store.(telegramAccessReader)
	if !ok || msg.ChannelType != "telegram" || !msg.ProvenPrivateRoute || msg.TelegramFullAccessRevision <= 0 ||
		msg.ResolvedUserID == "" || msg.ChannelInstanceID == "" || msg.ChatID == "" {
		return ctx
	}
	return interact.WithFullAccess(ctx, func(call context.Context, owner string) bool {
		actor, valid := interact.TurnActorFrom(call)
		if !valid || owner != msg.ResolvedUserID || actor.UserID != owner || actor.Channel != "telegram" ||
			actor.ChannelInstance != msg.ChannelInstanceID || actor.ExternalID != msg.UserID ||
			skill.ChatIDFrom(call) != msg.ChatID || skill.UserIDFrom(call) != owner || skill.RemoteCallerFrom(call) != "" ||
			a.guardConversation(call, msg.ChatID) != nil || a.verifiedPrivateOwner(call, msg) != owner {
			return false
		}
		enabled, revision, err := store.TelegramFullAccess(call, owner, msg.UserID)
		return err == nil && enabled && revision == msg.TelegramFullAccessRevision
	})
}
