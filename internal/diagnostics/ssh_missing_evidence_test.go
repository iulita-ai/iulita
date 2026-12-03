package diagnostics

import (
	"strings"
	"testing"
)

func TestSSHMissingInvocationRendersKnownLocalCause(t *testing.T) {
	r := Result{
		Outcome: OutcomeBlocked, DispatchState: NotDispatched,
		EffectKind: EffectNone, EffectState: EffectStateNone,
		Verification: VerificationNotApplicable,
		Cause:        &Cause{Category: CategoryInternal, Code: "ssh_tool_not_invoked", Stage: "synthesis", RootCauseKnown: true},
	}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ locale, reason, uncertainty string }{
		{"en", "model did not invoke the required tool", "no evidence"},
		{"ru", "модель не вызвала нужный инструмент", "Данных для вывода"},
	} {
		t.Run(test.locale, func(t *testing.T) {
			text := RenderResult(r, test.locale)
			if !strings.Contains(text, test.reason) || !strings.Contains(text, test.uncertainty) {
				t.Fatalf("missing source-owned explanation: %q", text)
			}
			if strings.Contains(text, "ssh_tool_not_invoked") || strings.Contains(text, "synthesis") {
				t.Fatalf("internal code escaped renderer: %q", text)
			}
		})
	}
}
