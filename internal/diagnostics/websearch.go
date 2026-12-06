package diagnostics

import (
	"fmt"
	"strings"
)

// CodeWebSearchFailed identifies a completed search with provider failures and no usable results.
const CodeWebSearchFailed = "websearch_failed"

var webSearchProviderNames = map[string]string{
	"websearch_brave":      "Brave Search",
	"websearch_duckduckgo": "DuckDuckGo",
	"websearch_kagi":       "Kagi",
	"websearch_exa":        "Exa",
}

func renderWebSearchFailure(facts []Fact, ru bool) string {
	prefix := "Web search failed."
	if ru {
		prefix = "Веб-поиск не удался."
	}
	parts := []string{prefix}
	for _, fact := range facts {
		name, ok := webSearchProviderNames[fact.Key]
		if !ok {
			continue
		}
		if fact.Number != nil {
			parts = append(parts, webSearchStatus(name, *fact.Number, ru))
			continue
		}
		switch fact.Code {
		case "timeout":
			if ru {
				parts = append(parts, name+" не ответил вовремя.")
			} else {
				parts = append(parts, name+" timed out.")
			}
		case "network":
			if ru {
				parts = append(parts, "Не удалось связаться с "+name+".")
			} else {
				parts = append(parts, "Could not connect to "+name+".")
			}
		case "bad_response":
			if ru {
				parts = append(parts, name+" вернул ответ в неожиданном формате.")
			} else {
				parts = append(parts, name+" returned an unexpected response format.")
			}
		case "unknown":
			if ru {
				parts = append(parts, name+" не смог выполнить поиск.")
			} else {
				parts = append(parts, name+" could not complete the search.")
			}
		}
	}
	return strings.Join(parts, " ")
}

func webSearchStatus(provider string, status int64, ru bool) string {
	switch status {
	case 202:
		if ru {
			return fmt.Sprintf("%s вернул HTTP %d вместо результатов.", provider, status)
		}
		return fmt.Sprintf("%s returned HTTP %d instead of search results.", provider, status)
	case 429:
		if ru {
			return fmt.Sprintf("%s ограничил число запросов (HTTP %d).", provider, status)
		}
		return fmt.Sprintf("%s rate-limited the search (HTTP %d).", provider, status)
	case 402:
		if ru {
			return fmt.Sprintf("%s потребовал оплату (HTTP %d).", provider, status)
		}
		return fmt.Sprintf("%s requires payment (HTTP %d).", provider, status)
	default:
		if ru {
			return fmt.Sprintf("%s вернул ошибку HTTP %d.", provider, status)
		}
		return fmt.Sprintf("%s returned HTTP %d.", provider, status)
	}
}
