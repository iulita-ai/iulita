package handlers

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.uber.org/zap"
)

type failedDelivery struct{ calls int }

func (s *failedDelivery) SendMessage(context.Context, string, string) error {
	s.calls++
	return errors.New("synthetic delivery outage")
}
func TestCompletedJobDeliveryFailureDoesNotReplayComputation(t *testing.T) {
	provider := &fixedProvider{content: "computed once"}
	sender := &failedDelivery{}
	h := NewAgentJobHandler(memStore(t), provider, nil, nil, sender, zap.NewNop())
	out, err := handle(t, h, agentJobPayload{JobID: 1, JobName: "test", Prompt: "compute", DeliveryChatID: "42"})
	if err != nil || provider.calls != 1 || sender.calls != 1 || !strings.Contains(out, `"delivery":"unconfirmed"`) {
		t.Fatalf("%s %v", out, err)
	}
}
