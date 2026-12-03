package slack

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"
	slackapi "github.com/slack-go/slack"
)

func TestNativeSlackFriendlyFailuresRemainNegative(t *testing.T) {
	for _, fixture := range []struct {
		api  searchAPI
		want diagnostics.Outcome
	}{
		{nil, diagnostics.OutcomeBlocked},
		{&fakeSearchAPI{searchErr: slackapi.SlackErrorResponse{Err: "invalid_auth"}}, diagnostics.OutcomeFailed},
		{&fakeSearchAPI{}, diagnostics.OutcomeUnknown},
		{&fakeSearchAPI{search: &slackapi.SearchMessages{}}, diagnostics.OutcomeSucceeded},
	} {
		result, err := skill.Invoke(context.Background(), newTestSkill(fixture.api, fakeOwnerStore{}), json.RawMessage(`{"mode":"search","query":"private query"}`))
		if (err != nil && fixture.want != diagnostics.OutcomeUnknown) || result.Diagnostic.Outcome != fixture.want {
			t.Fatalf("SDK outcome lost behind neutral text: %+v %v", result.Diagnostic, err)
		}
	}
}
