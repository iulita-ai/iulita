package memory

import (
	"regexp"
	"strings"
)

// ProfileRequest recognizes common direct requests for a personal profile or
// insights while the former derived memory is quarantined.
var profileRequest = regexp.MustCompile(`(?i)(инсайт.{0,30}(обо мне|про меня)|мои инсайт|(пришли|покажи|перечисли).{0,16}инсайт[а-я]*[.!?]?$|вывод.{0,30}обо мне|что.{0,20}(знаешь|помнишь).{0,16}(обо мне|про меня)|факт.{0,20}(обо мне|про меня|о себе)|что.{0,16}(ты )?запомнил.{0,20}(обо мне|про меня)|what.{0,24}(know|remember).{0,16}about me|insights? (about me|on me)|facts? about me|^(/insights|/facts|list (my )?insights)($|\s))`)

// ProfileUnavailable detects a direct profile request and supplies its safe fallback.
func ProfileUnavailable(text, locale string) (string, bool) {
	if !profileRequest.MatchString(strings.TrimSpace(text)) {
		return "", false
	}
	if strings.HasPrefix(locale, "ru") || strings.ContainsAny(text, "абвгдежзийклмнопрстуфхцчшщэюяАБВГДЕЖЗИЙКЛМНОПРСТУФХЦЧШЩЭЮЯ") {
		return "Личные инсайты и автоматический профиль временно недоступны. Сохранённые записи можно искать по теме.", true
	}
	return "Personal insights and the automatic profile are temporarily unavailable. You can search saved records by topic.", true
}
