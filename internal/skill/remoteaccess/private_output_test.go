package remoteaccess

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	engine "github.com/iulita-ai/iulita/internal/remoteaccess"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/interact"
)

type recordingPrivateConfirmer struct {
	confirmations int
	deliveries    int
	privateText   string
}

func (c *recordingPrivateConfirmer) Confirm(_ context.Context, _ interact.Confirmation, actor interact.Actor) (interact.Decision, error) {
	c.confirmations++
	return interact.Decision{Approved: true, Actor: actor}, nil
}
func (c *recordingPrivateConfirmer) DeliverPrivateResult(_ context.Context, actor interact.Actor, _, text string) error {
	if actor.UserID != "owner" {
		return engine.ErrDenied
	}
	c.deliveries++
	c.privateText = text
	return nil
}

func TestSSHAnalysisDoesNotDuplicateRawOutputInChat(t *testing.T) {
	for _, analysis := range []bool{false, true} {
		t.Run(map[bool]string{false: "private_only", true: "model_analysis"}[analysis], func(t *testing.T) {
			svc, native, ctx, input, transport := fixture(t, "exec")
			enableModelGrant(t, svc) // A grant alone must not alter private-only delivery.
			ctx = skill.WithTurnTaint(ctx)
			var request engine.ExecuteRequest
			if err := json.Unmarshal(input, &request); err != nil {
				t.Fatal(err)
			}
			request.ModelOutput = analysis
			input, _ = json.Marshal(request)
			confirmer := &recordingPrivateConfirmer{}
			ctx = interact.WithConfirmer(ctx, confirmer)
			transport.run = func(context.Context) (engine.TransportResult, error) {
				exit := 0
				return engine.TransportResult{Dispatched: true, ExitCode: &exit, Stdout: []byte("RAW-OWNER-OUTPUT-CANARY")}, nil
			}
			result, err := skill.Invoke(ctx, native, input)
			if err != nil || transport.calls.Load() != 1 || confirmer.confirmations != 1 || result.Diagnostic.NativeRef == nil {
				t.Fatalf("native command changed: %v", err)
			}
			want := 1
			if analysis {
				want = 0
			}
			if confirmer.deliveries != want {
				t.Fatalf("raw deliveries=%d want=%d", confirmer.deliveries, want)
			}
			if !analysis && !strings.Contains(confirmer.privateText, "RAW-OWNER-OUTPUT-CANARY") {
				t.Fatal("existing owner-only output delivery was lost")
			}
			x := svc.Snapshot(engine.Scope{OwnerID: "owner", CallerID: "remote_exec"}).Executions[result.Diagnostic.NativeRef.ID]
			artifact, err := svc.Artifact(engine.Scope{OwnerID: "owner", CallerID: "remote_exec"}, x.ArtifactID)
			if err != nil || artifact.Stdout != "RAW-OWNER-OUTPUT-CANARY" {
				t.Fatal("owner's original artifact was removed")
			}
			if analysis && result.ModelOutputRevalidate == nil {
				t.Fatal("released output lost its native authority callback")
			}
		})
	}
}
