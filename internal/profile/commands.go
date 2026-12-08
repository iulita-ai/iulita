package profile

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/iulita-ai/iulita/internal/memory"
)

// Respond handles owner-facing profile requests before invoking any model.
func Respond(ctx context.Context, repo Repository, scope Scope, text, locale string) (string, bool) {
	fields := strings.Fields(text)
	fallback, profileRequest := memory.ProfileUnavailable(text, locale)
	if len(fields) == 0 {
		return "", false
	}
	command := strings.EqualFold(fields[0], "/memory") || strings.EqualFold(fields[0], "/insights") || strings.EqualFold(fields[0], "/facts")
	if !command && !profileRequest {
		return "", false
	}
	if scope.Owner == "" || repo == nil {
		if fallback != "" {
			return fallback, true
		}
		return "Личная память доступна в подтверждённом личном чате.", true
	}
	action := ""
	if strings.EqualFold(fields[0], "/memory") && len(fields) > 1 {
		action = strings.ToLower(fields[1])
	}
	switch action {
	case "on", "off", "history":
		from := time.Now().UTC()
		if action == "history" {
			if len(fields) != 3 {
				return "Укажи число дней: /memory history 30", true
			}
			days, err := strconv.Atoi(fields[2])
			if err != nil || days < 1 || days > 365 {
				return "Выбери от 1 до 365 дней.", true
			}
			from = from.AddDate(0, 0, -days)
		}
		if err := repo.SetProfileScope(ctx, scope, action != "off", from); err != nil {
			return "Настройка памяти сейчас недоступна.", true
		}
		if action == "off" {
			return "Сообщения этого разговора исключены из общей памяти.", true
		}
		return "Этот разговор подключён к личной памяти. Подтверждённые доступные сообщения появятся после обработки.", true
	case "source":
		if len(fields) != 4 {
			return "Открыть основания: /memory source ID ревизия", true
		}
		evidence, err := repo.ProfileEvidence(ctx, scope.Owner, fields[2], fields[3])
		if err != nil || len(evidence) == 0 {
			return "Основания сейчас недоступны. Обнови список командой /memory.", true
		}
		var text strings.Builder
		for i := range evidence {
			source := &evidence[i]
			fmt.Fprintf(&text, "%s · %s · %s\n«%s»\n", source.Source.At.Format("2006-01-02"), source.Source.Kind, source.Source.Chat, source.Text)
		}
		return strings.TrimSpace(text.String()), true
	case "confirm", "correct", "forget":
		if len(fields) < 4 || (action == "correct" && len(fields) < 5) {
			return "Укажи ID и ревизию из /memory. Для correct добавь новое значение.", true
		}
		if err := repo.ProfileDecision(ctx, scope.Owner, fields[2], fields[3], action, strings.Join(fields[4:], " ")); err != nil {
			return "Пункт изменился или недоступен. Обнови список командой /memory.", true
		}
		return "Изменение личной памяти сохранено.", true
	case "", "list":
	default:
		return "/memory · список\n/memory source ID ревизия · основания\n/memory confirm|correct|forget ID ревизия\n/memory on|off · вклад текущего чата\n/memory history 30 · подключить доступную историю этого чата за 30 дней", true
	}
	entries, err := repo.ProfileEntries(ctx, scope.Owner)
	if err != nil {
		return "Личная память сейчас недоступна.", true
	}
	insights := strings.EqualFold(fields[0], "/insights") || strings.Contains(strings.ToLower(text), "инсайт") || strings.Contains(strings.ToLower(text), "insight")
	limit := 10
	for _, word := range fields {
		if n, err := strconv.Atoi(word); err == nil && n > 0 {
			limit = min(n, 30)
			break
		}
	}
	if strings.ContainsFunc(text, func(r rune) bool { return unicode.Is(unicode.Cyrillic, r) }) {
		locale = "ru"
	}
	return render(entries, insights, limit, locale), true
}

func render(entries []Entry, insights bool, limit int, locale string) string {
	var result strings.Builder
	remaining := limit
	for _, kind := range []string{"fact", "observation"} {
		if insights && kind == "fact" {
			continue
		}
		wroteHeader := false
		for _, entry := range entries {
			if entry.Kind != kind || remaining == 0 {
				continue
			}
			if !wroteHeader {
				if result.Len() > 0 {
					result.WriteString("\n")
				}
				if kind == "fact" {
					result.WriteString("Ты сообщил(а)\n")
				} else {
					result.WriteString("Наблюдения по твоим разговорам\n")
				}
				wroteHeader = true
			}
			if kind == "fact" {
				fmt.Fprintf(&result, "• Место жительства — %s. %s", entry.Value, entry.At.Format("2006-01-02"))
			} else {
				fmt.Fprintf(&result, "• Ты несколько раз спрашивал(а) про %s (%d реплик). Последняя — %s", entry.Value, entry.Count, entry.At.Format("2006-01-02"))
			}
			fmt.Fprintf(&result, " · %s %s\n", entry.ID, entry.Revision)
			remaining--
		}
	}
	if result.Len() == 0 {
		if !strings.HasPrefix(locale, "ru") && locale != "" {
			return "There are no substantiated entries in your personal memory yet."
		}
		return "Пока нет подтверждённых сведений по этому запросу."
	}
	return strings.TrimSpace(result.String())
}

type privateResponseKey struct{}

// WithPrivateResponse preserves a profile response for the caller while
// excluding it from future model transcripts and history search.
func WithPrivateResponse(ctx context.Context) context.Context {
	return context.WithValue(ctx, privateResponseKey{}, true)
}

// PrivateResponse reports whether the turn must be omitted from model history.
func PrivateResponse(ctx context.Context) bool {
	private, ok := ctx.Value(privateResponseKey{}).(bool)
	return ok && private
}

// IsRequest identifies a deterministic personal-memory request.
func IsRequest(text string) bool {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return false
	}
	switch strings.ToLower(fields[0]) {
	case "/memory", "/insights", "/facts":
		return true
	}
	_, recognized := memory.ProfileUnavailable(text, "")
	return recognized
}
