package diagnostics

import (
	"fmt"
	"strings"
	"testing"
)

func webFetchFailureFixture(status int64) Result {
	return Result{
		Outcome: OutcomeFailed, DispatchState: Dispatched,
		EffectKind: EffectNone, EffectState: EffectStateNone, Verification: VerificationFailed,
		Cause: &Cause{Category: CategoryProvider, Code: CodeWebFetchFailed},
		Facts: []Fact{{Key: "http_status", Number: &status, Visibility: VisibilityOwner, Provenance: "native_control"}},
	}
}

func TestWebFetchStatusRendering(t *testing.T) {
	for _, tc := range []struct {
		status int64
		en, ru string
	}{
		{403, "site refused", "Сайт отклонил"},
		{404, "page was not found", "Страница не найдена"},
		{429, "site limited", "Сайт ограничил"},
		{503, "Could not load the page", "Не удалось загрузить страницу"},
	} {
		r := webFetchFailureFixture(tc.status)
		ctx, obs := Begin(WithScope(t.Context(), testScope()), FamilyHTTP, "webfetch")
		finished := End(ctx, obs, r)
		for locale, want := range map[string]string{"en": tc.en, "ru-RU": tc.ru} {
			for _, text := range []string{RenderResult(r, locale), RenderObservation(finished, locale)} {
				if !strings.Contains(text, want) || strings.Count(text, fmt.Sprintf("HTTP %d", tc.status)) != 1 ||
					strings.Contains(text, "permission") || strings.Contains(text, "разрешени") || strings.Contains(text, CodeWebFetchFailed) {
					t.Errorf("unexpected %s response for status %d: %s", locale, tc.status, text)
				}
			}
		}
	}
}

func TestWebFetchStatusRequiresNativeReadFailure(t *testing.T) {
	for name, modify := range map[string]func(*Result){
		"wrong code":         func(r *Result) { r.Cause.Code = "scope_missing" },
		"wrong category":     func(r *Result) { r.Cause.Category = CategoryPolicy },
		"no cause":           func(r *Result) { r.Cause = nil },
		"no status":          func(r *Result) { r.Facts = nil },
		"another fact":       func(r *Result) { r.Facts[0].Key = "bytes" },
		"two statuses":       func(r *Result) { r.Facts = append(r.Facts, r.Facts[0]) },
		"outside HTTP range": func(r *Result) { *r.Facts[0].Number = 600 },
		"ok":                 func(r *Result) { *r.Facts[0].Number = 200 },
		"private":            func(r *Result) { r.Facts[0].Visibility = VisibilityPrivate },
		"other source":       func(r *Result) { r.Facts[0].Provenance = "provider_control" },
		"local block":        func(r *Result) { r.DispatchState = NotDispatched },
		"pending":            func(r *Result) { r.Outcome = OutcomePending },
		"possible write":     func(r *Result) { r.EffectKind, r.EffectState = EffectRemoteWrite, EffectStateUnknown },
	} {
		t.Run(name, func(t *testing.T) {
			r := webFetchFailureFixture(403)
			modify(&r)
			if _, ok := WebFetchFailureStatus(r); ok || strings.Contains(RenderResult(r, "en"), "HTTP ") {
				t.Fatalf("invalid result was classified as a web page response: %+v", r)
			}
		})
	}
}
