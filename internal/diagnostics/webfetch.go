package diagnostics

import (
	"fmt"
	"net/http"
)

// CodeWebFetchFailed identifies an HTTP response that webfetch could not use as a page.
const CodeWebFetchFailed = "webfetch_failed"

// WebFetchFailureStatus recognizes only a failed read with a single native HTTP
// status. Callers must also verify the registered builtin before continuing a turn.
func WebFetchFailureStatus(r Result) (int, bool) {
	if r.Cause == nil || r.Cause.Code != CodeWebFetchFailed || r.Cause.Category != CategoryProvider ||
		r.Outcome != OutcomeFailed || r.DispatchState != Dispatched ||
		r.EffectKind != EffectNone || r.EffectState != EffectStateNone ||
		len(r.Facts) != 1 || len(r.CauseEvidence) != 0 || r.Validate() != nil {
		return 0, false
	}
	fact := r.Facts[0]
	if fact.Key != "http_status" || fact.Number == nil || *fact.Number == http.StatusOK ||
		fact.Visibility != VisibilityOwner || fact.Provenance != "native_control" {
		return 0, false
	}
	return int(*fact.Number), true
}

func renderWebFetchFailure(status int, ru bool) string {
	switch status {
	case http.StatusForbidden:
		if ru {
			return "Сайт отклонил запрос страницы (HTTP 403)."
		}
		return "The site refused the request for this page (HTTP 403)."
	case http.StatusNotFound:
		if ru {
			return "Страница не найдена (HTTP 404)."
		}
		return "The page was not found (HTTP 404)."
	case http.StatusTooManyRequests:
		if ru {
			return "Сайт ограничил число запросов (HTTP 429)."
		}
		return "The site limited the number of requests (HTTP 429)."
	default:
		if ru {
			return fmt.Sprintf("Не удалось загрузить страницу (HTTP %d).", status)
		}
		return fmt.Sprintf("Could not load the page (HTTP %d).", status)
	}
}
