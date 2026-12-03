package telegram

import (
	"context"
	"strings"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/i18n"
	"github.com/iulita-ai/iulita/internal/skill"
	weatherSkill "github.com/iulita-ai/iulita/internal/skill/weather"
)

type doctorArgumentKey struct{}
type doctorDeliveryKey struct{}
type doctorDeliveryGuard struct{ check func(context.Context) error }

func doctorDeliveryContext(ctx context.Context) context.Context {
	guard := &doctorDeliveryGuard{}
	ctx = context.WithValue(ctx, doctorDeliveryKey{}, guard)
	return weatherSkill.WithCommandGuard(ctx, func(check context.Context) error {
		if guard.check != nil {
			return guard.check(check)
		}
		return check.Err()
	})
}

// RegisterDoctorCommand shares the proven private-route and topic guards used
// by /status, including the final guard immediately before sending a reply.
func (c *Channel) RegisterDoctorCommand(service *diagnostics.Service) {
	c.RegisterCommand("/doctor", "Explain recent operations in this private conversation", func(ctx context.Context, conversation string) string {
		locale := i18n.LocaleFrom(ctx).String()
		if service == nil || !service.ExplainEnabled() {
			return dayText(locale, "Diagnostics are disabled.", "Диагностика отключена.")
		}
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		owner := skill.UserIDFrom(ctx)
		if _, ok := c.weatherTarget(ctx, conversation, owner); !ok {
			return ""
		}
		ctx, err := service.BindScope(ctx, diagnostics.Scope{OwnerID: owner, CallerID: owner, ConversationID: conversation, Domain: diagnostics.DomainPersonal, Private: true})
		if err != nil {
			return dayText(locale, "Diagnostic history is unavailable.", "История диагностики недоступна.")
		}
		scope, _ := diagnostics.ScopeFrom(ctx)
		if guard, ok := ctx.Value(doctorDeliveryKey{}).(*doctorDeliveryGuard); ok && guard != nil && scope.Generation > 0 {
			guard.check = func(check context.Context) error { return service.CheckScope(check, scope) }
		}
		argument, ok := ctx.Value(doctorArgumentKey{}).(string)
		if !ok {
			argument = ""
		}
		if argument != "" && argument != "last" {
			item, readErr := service.Read(ctx, scope, argument)
			if readErr != nil {
				return dayText(locale, "Diagnostic record is unavailable.", "Диагностическая запись недоступна.")
			}
			return diagnostics.RenderObservation(item, locale)
		}
		text, doctorErr := service.Doctor(ctx, scope, locale)
		if doctorErr != nil && text == "" {
			return dayText(locale, "Diagnostic history is unavailable.", "История диагностики недоступна.")
		}
		return text
	})
}

func doctorArgument(ctx context.Context, fields []string) context.Context {
	if len(fields) == 2 && len(fields[1]) <= 256 && !strings.ContainsAny(fields[1], "\x00\r\n") {
		return context.WithValue(ctx, doctorArgumentKey{}, fields[1])
	}
	return ctx
}
