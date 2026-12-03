package channel

import (
	"context"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

type unverifiedSender struct{ calls int }

func (s *unverifiedSender) SendMessage(context.Context, string, string) error { s.calls++; return nil }
func TestLegacySendNilIsNotDeliveryProof(t *testing.T) {
	s := &unverifiedSender{}
	r, err := SendMessageDiagnostic(context.Background(), s, "chat", "text")
	if err != nil || s.calls != 1 || r.Verification == diagnostics.VerificationVerified || r.Outcome == diagnostics.OutcomeSucceeded {
		t.Fatalf("%+v %v calls=%d", r, err, s.calls)
	}
}
