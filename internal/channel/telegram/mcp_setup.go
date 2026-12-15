package telegram

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/go-telegram/bot/models"
	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/i18n"
	"github.com/iulita-ai/iulita/internal/mcpclient"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/interact"
)

var errMCPSetupUnavailable = errors.New("cannot present MCP setup in Telegram")

// SetMCPOAuthRedirect configures the trusted dashboard address before Start.
func (c *Channel) SetMCPOAuthRedirect(redirect string) {
	c.mcpOAuthRedirect = ""
	if _, err := mcpclient.SetupURL(redirect, ""); err == nil && !c.testEnvironment {
		c.mcpOAuthRedirect = redirect
	}
}

type mcpSetupKey struct{}

// One private handler invocation owns this button. Neither the destination
// nor the button text can come from the model's response.
type mcpSetupButton struct {
	actor        interact.Actor
	conversation string
	target       channel.TelegramTarget
	label        string
	link         atomic.Pointer[string]
}

func (c *Channel) withMCPSetup(ctx context.Context, msg channel.IncomingMessage, target channel.TelegramTarget) (context.Context, *mcpSetupButton) {
	if c.mcpOAuthRedirect == "" || c.store == nil || !msg.TelegramDirect || !msg.ProvenPrivateRoute ||
		msg.ChannelType != "telegram" || msg.ChannelInstanceID != c.instanceID || !target.Private ||
		msg.ResolvedUserID == "" || msg.ResolvedUserID != target.OwnerID || target.InstanceID != c.instanceID {
		return ctx, nil
	}
	setup := &mcpSetupButton{
		actor:        interact.Actor{UserID: msg.ResolvedUserID, Channel: "telegram", ChannelInstance: c.instanceID, ExternalID: msg.UserID},
		conversation: msg.ChatID,
		target:       target,
		label:        dayText(i18n.ResolveLocale(msg.Locale, msg.LanguageCode).String(), "Authorize MCP", "Авторизовать MCP"),
	}
	ctx = context.WithValue(ctx, mcpSetupKey{}, setup)
	return interact.WithMCPSetupSender(ctx, func(call context.Context, owner, connectionID string) error {
		actor, ok := interact.TurnActorFrom(call)
		if !ok || call.Value(mcpSetupKey{}) != setup || actor != setup.actor || owner != actor.UserID ||
			skill.UserIDFrom(call) != owner || skill.ChatIDFrom(call) != setup.conversation ||
			skill.RemoteCallerFrom(call) != "" || !c.allowMCPSetup(call, setup) {
			return errMCPSetupUnavailable
		}
		link, err := mcpclient.SetupURL(c.mcpOAuthRedirect, connectionID)
		if err != nil || !setup.link.CompareAndSwap(nil, &link) {
			return errMCPSetupUnavailable
		}
		return nil
	}), setup
}

func (c *Channel) allowMCPSetup(ctx context.Context, setup *mcpSetupButton) bool {
	if channel.GuardDiagnosticDelivery(ctx) != nil {
		return false
	}
	user, err := c.store.GetUserByChannel(ctx, "telegram", setup.actor.ExternalID)
	if err != nil || user == nil || user.Disabled || user.MustChangePass || user.ID != setup.actor.UserID {
		return false
	}
	target, _, valid := c.actorTarget(ctx, setup.conversation, setup.actor)
	return valid && target == setup.target && ctx.Err() == nil
}

// sendMCPSetup publishes the literal reply and protected URL button together.
// The handler may have outlived its original channel during shutdown.
func (c *Channel) sendMCPSetup(root, ctx context.Context, setup *mcpSetupButton, text string, replyTo int) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	stop := context.AfterFunc(root, cancel)
	defer stop()
	link := setup.link.Load()
	params := verbatimParams(setup.target.ChatID, text, replyTo, 0)
	if root.Err() != nil || link == nil || len(params) != 1 || !c.allowMCPSetup(ctx, setup) {
		return errMCPSetupUnavailable
	}
	p := params[0]
	p.MessageThreadID = setup.target.ThreadID
	p.ProtectContent = true
	p.ReplyMarkup = models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{{{Text: setup.label, URL: *link}}}}
	sent, err := c.sendTelegramMessage(ctx, p)
	if err != nil || sent == nil || sent.ID <= 0 {
		return errMCPSetupUnavailable
	}
	if c.sentMsgs != nil {
		c.sentMsgs.record(setup.target.ChatID, sent.ID, "", setup.target.ThreadID)
	}
	return nil
}
