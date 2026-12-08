package assistant

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/eventbus"
	"github.com/iulita-ai/iulita/internal/i18n"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/profile"
	"github.com/iulita-ai/iulita/internal/security"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/storage"
)

type approvedToolKey struct{}

func terminalErrorMessage(ctx context.Context, name string, err error) string {
	if name == "translate" {
		return translationErrorMessage(ctx, err)
	}
	if name == "diagnose" {
		if strings.HasPrefix(i18n.LocaleFrom(ctx).String(), "ru") {
			return "Диагностическая история недоступна для этого запроса."
		}
		return "Diagnostic history is unavailable for this request."
	}
	return diagnostics.RenderResult(diagnostics.DefaultResult(err), i18n.LocaleFrom(ctx).String())
}

func terminalCombinedMessage(ctx context.Context, calls []llm.ToolCall) string {
	for _, call := range calls {
		if call.Name == "translate" {
			return i18n.T(ctx, "TranslationCombined")
		}
	}
	if strings.HasPrefix(i18n.LocaleFrom(ctx).String(), "ru") {
		return "Операция с готовым ответом должна вызываться отдельно. Инструменты в этом наборе не запускались."
	}
	return "An operation with a final native response must be called alone. No tools in this batch were executed."
}

func (a *Assistant) isTerminalTool(name string) bool {
	s, ok := a.registry.Registered(name)
	if !ok {
		return false
	}
	terminal, ok := s.(skill.TerminalDeclarer)
	return ok && terminal.TerminalResult()
}
func (a *Assistant) hasTerminalCall(calls []llm.ToolCall) bool {
	for _, call := range calls {
		if a.isTerminalTool(call.Name) {
			return true
		}
	}
	return false
}

type finalResponsePolicy uint8

const (
	mutableResponse finalResponsePolicy = iota
	literalImmutableResponse
	formattedImmutableResponse
)

// finishResponse preserves literal delivery for immutable native operations.
func (a *Assistant) finishResponse(ctx context.Context, chatID, userID, response string, immutable bool, iterations int, exchanges []llm.ToolExchange) (string, error) {
	policy := mutableResponse
	if immutable {
		policy = literalImmutableResponse
	}
	return a.finalizeResponse(ctx, chatID, userID, response, policy, iterations, exchanges)
}

// finalizeResponse has one persistence/event path. Both immutable policies
// bypass mutating hooks and the self-improvement transcript; presentation is
// independent, so an approved analysis can retain safe channel formatting.
func (a *Assistant) finalizeResponse(ctx context.Context, chatID, userID, response string, policy finalResponsePolicy, iterations int, exchanges []llm.ToolExchange) (string, error) {
	immutable := policy != mutableResponse
	if err := a.guardConversation(context.WithoutCancel(ctx), chatID); err != nil {
		return "", err
	}
	if !immutable {
		a.runPostHooks(ctx, &response)
	}
	// An upstream deadline can expire just before finalization. Persist already
	// completed work with a bounded context, without resubmitting the operation.
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := a.guardConversation(saveCtx, chatID); err != nil {
		return "", err
	}
	id := a.saveAssistantResponse(saveCtx, chatID, response)
	if immutable && id == 0 {
		return "", fmt.Errorf("could not save completed operation result")
	}
	switch policy {
	case literalImmutableResponse:
		channel.MarkVerbatimResponse(ctx)
	case formattedImmutableResponse:
		channel.MarkImmutableFormattedResponse(ctx)
	}
	if !immutable {
		a.maybeEnqueueSkillReview(saveCtx, chatID, userID, iterations, id, summarizeToolExchanges(exchanges))
	}
	if !immutable && iterations >= 3 && id > 0 {
		owner, _ := storage.ModelHistoryOwner(ctx)
		if writer, ok := a.store.(interface {
			RecordWorkflowLesson(context.Context, string, string, int64) error
		}); ok && owner != "" && hasFailedToolExchange(exchanges) {
			if err := writer.RecordWorkflowLesson(saveCtx, owner, chatID, id); err != nil {
				a.logger.Warn("workflow lesson unavailable")
			}
		}
	}
	if profile.PrivateResponse(ctx) || hasToolCall(exchanges, "remember") {
		a.notifyStatus(saveCtx, chatID, channel.StatusEvent{Type: "skip_bookmark"})
	}
	if a.bus != nil {
		a.bus.Publish(saveCtx, eventbus.Event{Type: eventbus.ResponseSent, Payload: eventbus.ResponseSentPayload{ChatID: chatID, Response: security.RedactSensitiveText(response), Time: time.Now()}})
	}
	return response, nil
}

func (a *Assistant) unavailableToolMessage(ctx context.Context, name string) string {
	if a.isTerminalTool(name) {
		if name == "translate" {
			return i18n.T(ctx, "TranslationUnavailable")
		}
		return terminalErrorMessage(ctx, name, diagnostics.ErrDisabled)
	}
	return fmt.Sprintf("error: unknown skill %q", name)
}
func terminalErrorCode(err error) string {
	var coded interface{ ErrorCode() string }
	if errors.As(err, &coded) {
		return coded.ErrorCode()
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "timeout"
	}
	return "provider_unavailable"
}
func translationErrorMessage(ctx context.Context, err error) string {
	key := "TranslationFailed"
	switch terminalErrorCode(err) {
	case "invalid_input", "unsupported_language", "same_language":
		key = "TranslationInvalidInput"
	case "text_too_long":
		key = "TranslationTooLong"
	case "busy", "rate_limited":
		key = "TranslationBusy"
	case "auth_failed", "permission_denied":
		key = "TranslationAccessDenied"
	case "timeout", "cancelled":
		key = "TranslationTimeout"
	case "incomplete_result", "protocol_error":
		key = "TranslationIncomplete"
	case "not_configured", "disabled", "forbidden", "credential_revoked", "runtime_unavailable":
		key = "TranslationUnavailable"
	}
	return i18n.T(ctx, key)
}

// explicitTranslationRequest only suppresses unrelated substring force triggers
// in quoted source text. Tool choice stays semantic; this never forces a paid
// translation. Availability is intentionally irrelevant (revocation must not
// turn the quoted source into an action).
func (a *Assistant) explicitTranslationRequest(text string) bool {
	if _, ok := a.registry.Registered("translate"); !ok {
		return false
	}
	return explicitTranslationText(text)
}

// explicitTranslationText recognizes source translation independently of tool
// registration or availability, so quoted imperatives never become live actions.
func explicitTranslationText(text string) bool {
	text = strings.ToLower(strings.TrimSpace(text))
	for _, polite := range []string{"please ", "пожалуйста, ", "пожалуйста ", "s’il vous plaît, ", "s'il vous plaît, ", "por favor, ", "por favor ", "נא ", "בבקשה ", "请"} {
		text = strings.TrimPrefix(text, polite)
	}
	for _, question := range []string{"can you translate", "could you translate", "would you translate", "можешь перевести", "можете перевести"} {
		if strings.HasPrefix(text, question) {
			rest := strings.TrimPrefix(text, question)
			if rest == "" || strings.HasPrefix(rest, " ") || strings.HasPrefix(rest, ":") {
				return true
			}
		}
	}
	for _, prefix := range []string{"translate", "переведи", "переведите", "traduis", "traduisez", "traduce", "traduzca", "翻译", "תרגם", "תרגמי", "תרגמו"} {
		if strings.HasPrefix(text, prefix) {
			rest := strings.TrimPrefix(text, prefix)
			if rest == "" || strings.HasPrefix(rest, " ") || strings.HasPrefix(rest, ":") || prefix == "翻译" {
				return true
			}
		}
	}
	return false
}

func hasFailedToolExchange(exchanges []llm.ToolExchange) bool {
	for _, exchange := range exchanges {
		for _, result := range exchange.Results {
			if result.IsError {
				return true
			}
		}
	}
	return false
}
