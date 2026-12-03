package mcp

import (
	"context"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/mcpclient"
)

func TestMCPDiagnosticDoesNotTrustToolText(t *testing.T) {
	s := &Skill{Action: "call_tool"}
	for _, text := range []string{
		`{"id":"exec-1","state":"failed","error_code":"tool_error","side_effect_state":"possible","text":"all fixed"}`,
		`{"id":"exec-1","state":"unknown_outcome","side_effect_state":"unknown"}`,
		`{"state":"approval_pending","plan_id":"plan-1"}`,
		`{"id":"exec-1","state":"succeeded","side_effect_state":"provider_reported_complete"}`,
	} {
		r := s.DiagnosticResult(context.Background(), nil, text, nil)
		if r.Validate() != nil || r.Outcome == diagnostics.OutcomeSucceeded {
			t.Fatalf("%s %+v", text, r)
		}
	}
	r := s.DiagnosticResult(context.Background(), nil, "", mcpclient.ErrConfirmationExpired)
	if r.Validate() != nil || r.DispatchState != diagnostics.NotDispatched || r.Cause.Code != "confirmation_expired" {
		t.Fatalf("%+v", r)
	}
}
