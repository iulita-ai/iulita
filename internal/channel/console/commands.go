package console

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/diagnostics"

	"github.com/iulita-ai/iulita/internal/i18n"
)

// slashCommand represents a locally-handled console command.
type slashCommand struct {
	name string
	desc string
	fn   func(m *tuiModel) string // returns text to display (empty = no output)
}

func builtinCommands(m *tuiModel) []slashCommand {
	t := func(key string) string { return i18n.T(m.ctx, key) }
	return []slashCommand{
		{"/help", t("CommandHelpDesc"), cmdHelp},
		{"/status", t("CommandStatusDesc"), cmdStatus},
		{"/doctor", "Explain recent operations in this console", cmdDoctor},
		{"/compact", t("CommandCompactDesc"), nil}, // handled async in Update
		{"/clear", t("CommandClearDesc"), cmdClear},
		{"/quit", t("CommandQuitDesc"), nil}, // handled specially in Update
		{"/exit", t("CommandExitDesc"), nil}, // alias
	}
}

func cmdHelp(m *tuiModel) string {
	var b strings.Builder
	b.WriteString(i18n.T(m.ctx, "CommandHelpHeader"))
	b.WriteString("\n\n")
	for _, cmd := range builtinCommands(m) {
		b.WriteString("  ")
		b.WriteString(m.styles.helpKey.Render(cmd.name))
		b.WriteString("  ")
		b.WriteString(m.styles.helpDesc.Render(cmd.desc))
		b.WriteString("\n")
	}
	b.WriteString("\n")
	b.WriteString(m.styles.helpDesc.Render(i18n.T(m.ctx, "CommandHelpFooter")))
	return b.String()
}

func cmdStatus(m *tuiModel) string {
	var b strings.Builder
	b.WriteString(m.styles.helpKey.Render(i18n.T(m.ctx, "CommandStatusHeader")))
	b.WriteString("\n\n")

	if sp := m.statusProvider; sp != nil {
		enabled := sp.EnabledSkills()
		total := sp.TotalSkills()
		disabled := total - enabled
		b.WriteString("  " + i18n.T(m.ctx, "CommandStatusSkills", map[string]any{"Enabled": enabled, "Disabled": disabled}) + "\n")

		cost := sp.DailyCost()
		b.WriteString("  " + i18n.T(m.ctx, "CommandStatusCost", map[string]any{"Cost": fmt.Sprintf("%.4f", cost)}) + "\n")

		inTok, outTok, reqs := sp.SessionStats()
		b.WriteString("  " + i18n.T(m.ctx, "CommandStatusSession", map[string]any{"Requests": reqs, "In": inTok, "Out": outTok}) + "\n")
	} else {
		b.WriteString("  " + i18n.T(m.ctx, "CommandStatusUnavailable") + "\n")
	}

	b.WriteString("  " + i18n.T(m.ctx, "CommandStatusMessages", map[string]any{"Count": m.msgCount}) + "\n")

	return b.String()
}

func cmdClear(m *tuiModel) string {
	if m.consoleCh != nil && m.consoleCh.clearFn != nil {
		ctx, cancel := context.WithTimeout(m.ctx, 5*time.Second)
		defer cancel()
		if err := m.consoleCh.clearFn(ctx, m.chatID); err != nil {
			return "Conversation clear unavailable."
		}
	}
	m.messages = m.messages[:0]
	m.streamBuf = ""
	m.refreshViewport()
	return ""
}

// trySlashCommand checks if input is a locally-handled command.
// Returns (handled bool, output string).
func trySlashCommand(m *tuiModel, input string) (bool, string) {
	trimmed := strings.TrimSpace(input)
	for _, cmd := range builtinCommands(m) {
		if strings.EqualFold(trimmed, cmd.name) {
			if cmd.fn == nil {
				return true, "" // /quit, /exit, /compact handled in Update
			}
			return true, cmd.fn(m)
		}
	}
	return false, ""
}

func cmdDoctor(m *tuiModel) string {
	if m.consoleCh == nil || m.consoleCh.diagnostics == nil || !m.consoleCh.diagnostics.ExplainEnabled() {
		return "Diagnostics are disabled."
	}
	ctx, cancel := context.WithTimeout(m.ctx, 2*time.Second)
	defer cancel()
	service := m.consoleCh.diagnostics
	ctx, request := channel.BeginDiagnosticRequest(ctx, service, channel.IncomingMessage{ChannelType: "console", ChatID: m.chatID, ResolvedUserID: m.userID, ProvenPrivateRoute: true})
	defer request.Finish(nil)
	// Explanation can remain enabled while passive observation is disabled.
	ctx, err := service.BindScope(ctx, diagnostics.Scope{OwnerID: m.userID, CallerID: m.userID, ConversationID: m.chatID, Domain: diagnostics.DomainPersonal, Private: true})
	if err != nil {
		return "Diagnostic history is unavailable."
	}
	scope, _ := diagnostics.ScopeFrom(ctx)
	text, err := service.Doctor(ctx, scope, i18n.LocaleFrom(ctx).String())
	if service.ValidateScope(ctx, scope) != nil {
		return "Diagnostic history is unavailable."
	}
	if err != nil && text == "" {
		return "Diagnostic history is unavailable."
	}
	return text
}
