package engine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/interact"
)

func TestWorkspaceFullAccessAndRevocation(t *testing.T) {
	for _, scenario := range []string{"enabled", "off", "legacy", "revoke", "mobile"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			var calls, explicit int
			var revoke func()
			remote := Tool{Definition: llm.ToolDefinition{Name: "remote_exec"}, Revision: "1", Effect: "unknown", InteractiveOnly: true, Isolated: true, RequiresFullAccess: true,
				Execute: func(call context.Context, f conversations.Fence, _ json.RawMessage) (string, error) {
					calls++
					confirmer := interact.ConfirmerFrom(call)
					action := interact.Confirmation{Nonce: "n", OperationID: "op", Fingerprint: "fp", Reason: interact.ConfirmSSHCommand, IssuedAt: time.Now(), ExpiresAt: time.Now().Add(time.Minute)}
					actor := interact.Actor{UserID: f.OwnerID}
					if d, err := confirmer.Confirm(call, action, interact.Actor{UserID: "other"}); err == nil || d.Approved {
						t.Fatal("cross-owner decision")
					}
					d, err := confirmer.Confirm(call, action, actor)
					if err != nil || !d.Approved || d.Actor.UserID != f.OwnerID || d.Standing != "" {
						t.Fatal("missing automatic decision", d, err)
					}
					if _, err = confirmer.Confirm(call, action, actor); !errors.Is(err, conversations.ErrApproval) {
						t.Fatal("nonce replay accepted")
					}
					if scenario == "revoke" {
						revoke()
						action.Nonce = "n2"
						if _, err = confirmer.Confirm(call, action, actor); !errors.Is(err, conversations.ErrApproval) {
							t.Fatal("revoked action approved")
						}
					}
					return "transient result", nil
				}}
			ordinary := Tool{Definition: llm.ToolDefinition{Name: "ordinary"}, Revision: "1", Effect: "mutating", Isolated: true, Actions: map[string]skill.ActionPolicy{"": {Effect: "mutating", Confirmation: true}}, Execute: func(context.Context, conversations.Fence, json.RawMessage) (string, error) {
				explicit++
				return "saved", nil
			}}
			enabled := scenario == "enabled" || scenario == "revoke"
			requests := 0
			provider := providerFunc(func(_ context.Context, r llm.Request) (llm.Response, error) {
				requests++
				visible := false
				for _, tool := range r.Tools {
					if tool.Name == "remote_exec" {
						visible = true
					}
				}
				if visible != enabled || strings.Contains(r.SystemPrompt, interact.FullAccessInstruction) != enabled {
					t.Fatal("wrong catalog or prompt", scenario, visible)
				}
				if requests == 1 && enabled {
					return llm.Response{ToolCalls: []llm.ToolCall{{ID: "ordinary", Name: "ordinary", Input: []byte("{}")}, {ID: "run", Name: "remote_exec", Input: []byte("{}")}}}, nil
				}
				if enabled && (scenario == "revoke" || len(r.ToolExchanges) == 0 || r.ToolExchanges[0].Results[1].Content != "transient result") {
					t.Fatal("unexpected synthesis after dispatch")
				}
				return llm.Response{Content: "done"}, nil
			})
			e, owner, c := engineFixture(t, provider, []Tool{ordinary, remote})
			e.Browser = scenario != "mobile"
			e.VerifyAuthority = func(context.Context, Authority) error { return nil }
			if err := e.Repo.EnableBrowserDrafts(ctx); err != nil {
				t.Fatal(err)
			}
			if scenario != "off" {
				var err error
				c, err = e.Repo.SetBrowserFullAccess(ctx, owner, c.ID, c.Version, true)
				if err != nil {
					t.Fatal(err)
				}
			}
			revoke = func() {
				current, err := e.Repo.Get(ctx, owner, c.ID)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = e.Repo.SetBrowserFullAccess(ctx, owner, c.ID, current.Version, false); err != nil {
					t.Fatal(err)
				}
			}
			auth := Authority{PrincipalType: "dashboard-web", OwnerID: owner, OwnerEpoch: 1, FamilyID: "session", DeviceID: "view", Scopes: []string{"chats:write"}}
			admit := WithAuthority(ctx, auth)
			if scenario != "legacy" {
				admit = WithWorkspaceTurn(admit)
			}
			turn, _, err := e.Accept(admit, owner, c.ID, conversations.Input{ClientMessageID: uuid.NewString(), Generation: c.Generation, Text: "run"})
			if err != nil {
				t.Fatal(err)
			}
			runOne(t, e, owner)
			got, err := e.Repo.GetTurn(ctx, owner, c.ID, turn.ID)
			if err != nil || requests == 0 || (scenario != "revoke" && got.State != "completed") || (enabled && (calls != 1 || explicit != 1)) || (!enabled && (calls != 0 || explicit != 0)) {
				t.Fatalf("state=%s requests=%d remote=%d ordinary=%d err=%v", got.State, requests, calls, explicit, err)
			}
		})
	}
}
