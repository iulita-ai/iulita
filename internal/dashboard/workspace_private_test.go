package dashboard

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iulita-ai/iulita/internal/auth"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/credential"
	"github.com/iulita-ai/iulita/internal/remoteaccess"
	"go.uber.org/zap"
)

const workspacePrivateFixture = "<b>local private output fixture</b>"
const workspacePrivateExecution = "d0384c0517554bf2ace773aac35bb149"
const workspacePrivateArtifact = "7e968fa956684548bb3b2471204cc735"

func workspacePrivateService(t *testing.T, owner string) *remoteaccess.Service {
	t.Helper()
	encryptor, err := config.NewEncryptor(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	vault := credential.NewStore(nil, encryptor, zap.NewNop())
	raw, err := json.Marshal(remoteaccess.Artifact{Stdout: workspacePrivateFixture, Stderr: "fixture stderr"})
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := vault.SealPrivate(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Now()
	catalog := map[string]any{
		"enabled": true,
		"executions": map[string]remoteaccess.Execution{
			workspacePrivateExecution: {ID: workspacePrivateExecution, OwnerID: owner, State: "completed", ApprovedAt: stamp.Add(-time.Minute), FinishedAt: stamp, ArtifactID: workspacePrivateArtifact, StdoutBytes: len(workspacePrivateFixture)},
		},
		"artifacts": map[string]any{
			workspacePrivateArtifact: map[string]any{"owner_id": owner, "ciphertext": sealed, "expires_at": stamp.Add(time.Hour)},
		},
	}
	path := filepath.Join(t.TempDir(), "catalog.json")
	data, err := json.Marshal(catalog)
	if err != nil || bytes.Contains(data, []byte(workspacePrivateFixture)) {
		t.Fatal("invalid encrypted fixture")
	}
	if err = os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	service, err := remoteaccess.NewService(path, vault, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	return service
}

func TestWorkspacePrivateDeliveryIsBoundAndOneShot(t *testing.T) {
	first := make(chan workspacePrivateFrame, 1)
	second := make(chan workspacePrivateFrame, 1)
	views := workspaceViews{active: map[string]workspaceView{
		"first":  {Owner: "owner", Session: "session", Conversation: "chat", Generation: 1, private: first, issued: map[string]struct{}{}},
		"second": {Owner: "owner", Session: "session", Conversation: "chat", Generation: 1, private: second, issued: map[string]struct{}{}},
	}}
	claims := &auth.Claims{UserID: "owner", SessionID: "session"}
	frame := workspacePrivateFrame{Execution: "instance", Stdout: "sensitive"}
	if views.deliverPrivate(&auth.Claims{UserID: "owner", SessionID: "other"}, "first", "chat", 1, frame) ||
		views.deliverPrivate(&auth.Claims{UserID: "other", SessionID: "session"}, "first", "chat", 1, frame) ||
		views.deliverPrivate(claims, "first", "chat", 2, frame) ||
		views.deliverPrivate(claims, "first", "other", 1, frame) {
		t.Fatal("wrong owner, session, conversation or generation queued a private result")
	}
	if !views.deliverPrivate(claims, "first", "chat", 1, frame) {
		t.Fatal("origin delivery refused")
	}
	select {
	case got := <-first:
		if got.Proof != "first" || got.Conversation != "chat" || got.Stdout != "sensitive" {
			t.Fatalf("origin frame %+v", got)
		}
	default:
		t.Fatal("origin frame is missing")
	}
	if len(second) != 0 || views.deliverPrivate(claims, "first", "chat", 1, frame) {
		t.Fatal("duplicate or broadcast")
	}
	views.close("first")
	if views.deliverPrivate(claims, "first", "chat", 1, workspacePrivateFrame{Execution: "new"}) {
		t.Fatal("revoked view accepted new data")
	}
	if got := privateResultText("test世界", 5); got != "test" || !strings.Contains(privateResultText(string([]byte{0xff}), 3), "\uFFFD") {
		t.Fatalf("broken UTF-8 normalization: %q", got)
	}
}
