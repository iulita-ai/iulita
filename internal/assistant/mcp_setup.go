package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"unicode"

	"github.com/google/uuid"

	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/i18n"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/interact"
	mcpskill "github.com/iulita-ai/iulita/internal/skill/mcp"
)

// Only short, explicit requests for sign-in or a sign-in link take the local
// route. A question, a quote or a request to execute a tool still uses chat.
func asksForMCPLogin(text string) bool {
	if len(text) > 512 || strings.ContainsAny(text, "\n;«»\"\x60") {
		return false
	}
	text = skill.TriggerText(skill.AuthoredIntentText(text))
	if explicitTranslationText(text) {
		return false
	}
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	})
	var mcp, login, link, request bool
	for _, word := range words {
		if strings.HasPrefix(word, "mcp_") {
			return false
		}
		switch word {
		case "не", "нет", "почему", "зачем", "что", "как", "объясни", "расскажи", "проверь", "вызови", "выполни",
			"вызвать", "выполнить", "удали", "отключи", "обнови", "найди",
			"not", "don", "why", "what", "how", "explain", "check", "call", "invoke", "execute", "run", "delete", "disconnect", "refresh":
			return false
		case "mcp":
			mcp = true
		case "oauth", "oauth2", "авторизации", "авторизацию", "авторизация", "входа", "вход", "login", "authorization", "authentication":
			login = true
		case "ссылку", "ссылка", "кнопку", "link", "url", "button":
			link = true
		case "авторизуй", "авторизовать", "авторизоваться", "переавторизуй", "authorize", "reauthorize", "authenticate":
			login, request = true, true
		case "открой", "запусти", "начни", "open", "start":
			request = true
		}
	}
	return mcp && login && (link || request)
}

func (a *Assistant) telegramSetupAvailable(ctx context.Context, msg channel.IncomingMessage) bool {
	if msg.ChannelType != "telegram" || !msg.TelegramDirect || !msg.ProvenPrivateRoute ||
		msg.ResolvedUserID == "" || skill.RemoteCallerFrom(ctx) != "" {
		return false
	}
	if _, ok := interact.MCPSetupSenderFrom(ctx); !ok {
		return false
	}
	registered, enabled := a.registry.Get("mcp_setup_link")
	setup, native := registered.(*mcpskill.Skill)
	return enabled && native && setup.Service != nil && setup.Action == "setup_link"
}

func (a *Assistant) telegramSetupReply(ctx context.Context, msg channel.IncomingMessage, result llm.ToolResult) (string, error) {
	owner := msg.ResolvedUserID
	if result.PendingApproval {
		return a.finishResponse(ctx, msg.ChatID, owner, result.Content, true, 0, nil)
	}
	sender, ok := interact.MCPSetupSenderFrom(ctx)
	var link mcpskill.SetupLink
	reply := "MCPSetupUnavailable"
	if ok && !result.IsError && result.Diagnostic != nil && result.Diagnostic.Confirmed(diagnostics.VerifyResourceReadback) &&
		json.Unmarshal([]byte(result.Content), &link) == nil && link.Target != "" && a.verifiedPrivateOwner(ctx, msg) == owner {
		id, key := link.Target, "MCPSetupAuthorize"
		if id == "select" {
			id, key = "", "MCPSetupSelect"
		}
		if err := sender(ctx, owner, id); err == nil {
			reply = key
		}
	}
	return a.finishResponse(ctx, msg.ChatID, owner, i18n.T(diagnosticContext(ctx), reply), true, 0, nil)
}

// Use the same admission checks and diagnostics as a model-requested tool.
// There is no reason to send an explicit login request through the model.
func (a *Assistant) directTelegramSetup(ctx context.Context, msg channel.IncomingMessage) (string, error) {
	call := llm.ToolCall{ID: uuid.NewString(), Name: "mcp_setup_link", Input: json.RawMessage(`{}`)}
	result := a.executeSkill(ctx, msg.ChatID, call, 0)
	return a.telegramSetupReply(ctx, msg, result)
}
