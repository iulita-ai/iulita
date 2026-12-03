package todoist

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"
	"go.uber.org/zap"
)

func TestNativeTodoistMissingIdentityCannotConfirmMutation(t *testing.T) {
	for _, body := range []string{`{}`, `{"error":"rejected"}`, `{"id":""}`} {
		client, _ := testServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
		result, _ := skill.Invoke(context.Background(), NewSkill(client, zap.NewNop()), json.RawMessage(`{"action":"create","content":"private task"}`))
		if result.Diagnostic.Outcome != diagnostics.OutcomeUnknown || result.Diagnostic.Confirmed(diagnostics.VerifyProviderAck) {
			t.Fatalf("missing entity promoted to success: %+v", result.Diagnostic)
		}
	}
}
