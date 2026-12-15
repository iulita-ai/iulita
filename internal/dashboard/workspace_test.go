package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fasthttp/websocket"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/iulita-ai/iulita/internal/auth"
	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/models"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/askuser"
	"github.com/iulita-ai/iulita/internal/skill/datetime"
	"github.com/iulita-ai/iulita/internal/skill/memory"
	"github.com/iulita-ai/iulita/internal/skill/weather"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
	"github.com/iulita-ai/iulita/internal/workspace"
)

type workspaceEcho struct{}

func (workspaceEcho) Complete(ctx context.Context, req llm.Request) (llm.Response, error) {
	if req.Message == "hold-request" {
		<-ctx.Done()
		return llm.Response{}, ctx.Err()
	}
	if req.Message == "ask-fixture" {
		if len(req.ToolExchanges) == 0 {
			return llm.Response{ToolCalls: []llm.ToolCall{{ID: "clarify", Name: "ask_user", Input: json.RawMessage(`{"question":"Which mode?","options":["Fast","Detailed"]}`)}}}, nil
		}
		return llm.Response{Content: "Clarification received: " + req.ToolExchanges[0].Results[0].Content}, nil
	}
	if req.Message == "remember-fixture" {
		if len(req.ToolExchanges) == 0 {
			return llm.Response{ToolCalls: []llm.ToolCall{{ID: "memory-action", Name: "remember", Input: json.RawMessage(`{"fact":"workspace approved fixture"}`)}}}, nil
		}
		return llm.Response{Content: "Memory decision: " + req.ToolExchanges[0].Results[0].Content}, nil
	}
	response := fmt.Sprintf("Reply: %s (%d previous messages)", req.Message, len(req.History))
	if strings.Contains(req.SystemPrompt, "fixture_instruction_anchor") {
		response += " with instruction"
	}
	return llm.Response{Content: response}, nil
}

type workspaceModels struct{ snapshot *llm.ProfileSnapshot }

func (m workspaceModels) AcquireProfileSnapshot() *llm.ProfileSnapshot { return m.snapshot }

func TestBrowserWorkspaceOwnerReplayAndDraft(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	accounts, err := sqlite.New(filepath.Join(t.TempDir(), "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer accounts.Close()
	if err = accounts.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	hash, err := auth.HashPassword("workspace-fixture")
	if err != nil {
		t.Fatal(err)
	}
	alice := &domain.User{ID: uuid.NewString(), Username: "alice", PasswordHash: hash, Role: domain.RoleRegular, SecurityEpoch: 1}
	bob := &domain.User{ID: uuid.NewString(), Username: "bob", PasswordHash: hash, Role: domain.RoleAdmin, SecurityEpoch: 1}
	for _, user := range []*domain.User{alice, bob} {
		if createErr := accounts.CreateUser(ctx, user); createErr != nil {
			t.Fatal(createErr)
		}
	}
	profiles := models.CandidateProfiles()
	bindings := map[string]llm.ProfileBinding{}
	for _, profile := range profiles {
		bindings[profile.ID] = llm.ProfileBinding{Profile: profile, Provider: workspaceEcho{}, Eligibility: "production_eligible"}
	}
	snapshot, err := llm.NewProfileSnapshot(1, models.Settings{SchemaVersion: 1, Profiles: profiles, Policy: models.Policy{Everyday: "ds-flash"}}, bindings)
	if err != nil {
		t.Fatal(err)
	}
	reg := skill.NewRegistry()
	reg.SetCapabilities([]string{"memory", "web"})
	reg.Register(datetime.New())
	reg.Register(askuser.New())
	reg.Register(memory.NewRemember(accounts))
	reg.Register(weather.New(nil, nil, nil))
	reg.AddManifest(&skill.Manifest{Name: "fixture-style", Description: "Fixture style", Type: skill.TextOnly, SystemPrompt: "fixture_instruction_anchor"})
	ws, err := workspace.Open(ctx, filepath.Join(t.TempDir(), "workspace.db"), accounts, workspaceModels{snapshot}, reg, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	done := make(chan error, 1)
	go func() { done <- ws.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("workspace did not shut down")
		}
	}()
	tokens := auth.NewService(accounts, "workspace-fixture-secret", time.Hour, time.Hour)
	getToken := func(user string) (string, string) {
		t.Helper()
		a, r, _, authErr := tokens.Login(ctx, user, "workspace-fixture")
		if authErr != nil {
			t.Fatal(authErr)
		}
		return a, r
	}
	a, refresh := getToken("alice")
	b, _ := getToken("bob")
	server := New(Config{Store: accounts, AuthService: tokens, Workspace: ws, RemoteAccess: workspacePrivateService(t, alice.ID), Logger: zap.NewNop(), StaticFS: fstest.MapFS{"index.html": {Data: []byte("workspace")}}})
	var viewProof string
	req := func(method, path, token, key string, body any, want int) []byte {
		t.Helper()
		var payload []byte
		if body != nil {
			payload, _ = json.Marshal(body)
		}
		request, requestErr := http.NewRequestWithContext(ctx, method, "http://127.0.0.1/api/workspace/v1/"+path, bytes.NewReader(payload))
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Origin", "http://127.0.0.1")
		if viewProof != "" {
			request.Header.Set("X-Iulita-View", viewProof)
		}
		if key != "" {
			request.Header.Set("Idempotency-Key", key)
		}
		response, requestErr := server.app.Test(request, 5000)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		defer response.Body.Close()
		got, requestErr := io.ReadAll(response.Body)
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		if response.StatusCode != want {
			t.Fatalf("%s %s: got %d want %d (%s)", method, path, response.StatusCode, want, got)
		}
		return got
	}
	for i, row := range []domain.ChatMessage{
		{ChatID: "web:" + alice.ID, UserID: alice.ID, Role: domain.RoleUser, Content: "earlier question"},
		{ChatID: "web:" + alice.ID, Role: domain.RoleAssistant, Content: "earlier answer"},
		{ChatID: "web:" + bob.ID, UserID: alice.ID, Role: domain.RoleUser, Content: "conflicting legacy owner"},
	} {
		row.CreatedAt = time.Unix(int64(i)+5, 0).UTC()
		if saveErr := accounts.SaveMessage(ctx, &row); saveErr != nil {
			t.Fatal(saveErr)
		}
	}
	legacyRequest := map[string]string{"title": "Main chat"}
	req("POST", "legacy/import", b, "", legacyRequest, 409)
	imported := req("POST", "legacy/import", a, "", legacyRequest, 201)
	if result := req("POST", "legacy/import", a, "", legacyRequest, 201); !bytes.Equal(result, imported) {
		t.Fatal("snapshot import duplicated the conversation")
	}
	var importedChat conversations.Conversation
	if decodeErr := json.Unmarshal(imported, &importedChat); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	firstHistory := req("GET", "conversations/"+importedChat.ID, a, "", nil, 200)
	if !bytes.Contains(firstHistory, []byte("earlier answer")) || bytes.Contains(firstHistory, []byte("conflicting legacy owner")) {
		t.Fatal("legacy snapshot mixed owners or lost a message")
	}
	req("GET", "conversations/"+importedChat.ID, b, "", nil, 404)
	accounts.SetWorkspaceHistoryReader(ws.LegacyPage)
	if saveErr := accounts.SaveMessage(ctx, &domain.ChatMessage{ChatID: "web:" + alice.ID, UserID: alice.ID, Role: domain.RoleAssistant, Content: "late split write"}); saveErr == nil {
		t.Fatal("old writer accepted a late append")
	}
	claims, err := tokens.ValidateToken(a)
	if err != nil {
		t.Fatal(err)
	}
	connection := auth.WithChannelSession(ctx, claims)
	replyCtx, reply := channel.WithReplyIdentity(connection)
	msg := channel.IncomingMessage{ChatID: "web:" + alice.ID, UserID: alice.ID, ResolvedUserID: alice.ID, ChannelType: "web", ClientMessageID: uuid.NewString(), Text: "from legacy socket"}
	fallback := func(context.Context, channel.IncomingMessage) (string, error) {
		t.Fatal("old assistant still selected")
		return "", nil
	}
	out, err := workspace.RouteLegacyWeb(replyCtx, accounts, ws, true, msg, fallback)
	if err != nil || !strings.Contains(out, "Reply: from legacy socket") || reply.Load() == 0 {
		t.Fatalf("compatibility turn %q id=%d err=%v", out, reply.Load(), err)
	}
	originalReply := reply.Load()
	if again, checkErr := workspace.RouteLegacyWeb(replyCtx, accounts, ws, true, msg, fallback); checkErr != nil || again != out || reply.Load() != originalReply {
		t.Fatalf("socket retry changed result %q %d %v", again, reply.Load(), checkErr)
	}
	if ok, checkErr := ws.StoreLegacyDelivery(ctx, accounts, alice.ID, "fixture-task-42", "background item"); !ok || checkErr != nil {
		t.Fatalf("background append ok=%t: %v", ok, checkErr)
	}
	if ok, checkErr := ws.StoreLegacyDelivery(ctx, accounts, alice.ID, "fixture-task-42", "background item"); ok || checkErr != nil {
		t.Fatalf("background retry ok=%t: %v", ok, checkErr)
	}
	legacyRows, err := accounts.GetHistory(ctx, msg.ChatID, 50)
	if err != nil || len(legacyRows) != 5 || legacyRows[3].ID != originalReply || legacyRows[4].Content != "background item" {
		t.Fatalf("old history len=%d: %v", len(legacyRows), err)
	}
	if page, historyErr := accounts.GetHistoryBefore(ctx, msg.ChatID, originalReply, 50); historyErr != nil || len(page) != 3 || page[2].Content != msg.Text {
		t.Fatalf("old cursor rows=%d: %v", len(page), historyErr)
	}
	common := req("GET", "conversations/"+importedChat.ID, a, "", nil, 200)
	if bytes.Count(common, []byte("background item")) != 1 || !bytes.Contains(common, []byte("Reply: from legacy socket")) {
		t.Fatal("modern and old histories disagree")
	}

	statsRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1/api/stats", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	statsRequest.Header.Set("Authorization", "Bearer "+a)
	statsResponse, err := server.app.Test(statsRequest, 5000)
	if err != nil {
		t.Fatal(err)
	}
	var stats struct {
		Messages int `json:"messages"`
	}
	statsErr := json.NewDecoder(statsResponse.Body).Decode(&stats)
	statsResponse.Body.Close()
	if statsErr != nil || statsResponse.StatusCode != 200 || stats.Messages != len(legacyRows) {
		t.Fatal("legacy dashboard count differs from the shared transcript", statsResponse.StatusCode, stats.Messages, statsErr)
	}

	legacyFact, handled, err := ws.RememberLegacyAnswer(replyCtx, accounts, alice.ID, strconv.FormatInt(originalReply, 10))
	if err != nil || !handled || legacyFact == 0 {
		t.Fatal("legacy bookmark did not resolve its numeric message ID", legacyFact, err)
	}
	var migrated struct{ Messages []conversations.Message }
	if decodeErr := json.Unmarshal(common, &migrated); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	for _, message := range migrated.Messages {
		if message.Text != out {
			continue
		}
		reply := req("POST", "conversations/"+importedChat.ID+"/messages/"+message.ID+"/remember", a, "", map[string]bool{"confirm_account_export": true}, 200)
		var bookmark struct {
			FactID int64 `json:"fact_id"`
		}
		if decodeErr := json.Unmarshal(reply, &bookmark); decodeErr != nil || bookmark.FactID != legacyFact {
			t.Fatal("old and current clients did not share the bookmark receipt", decodeErr)
		}
	}

	assertWorkspaceRefresh(t, server)

	req("GET", "capabilities", refresh, "", nil, 401)
	firstKey := uuid.NewString()
	firstInput := map[string]string{"title": "Карелия", "memory_mode": "isolated"}
	firstBody := req("POST", "conversations", a, firstKey, firstInput, 201)
	if got := req("POST", "conversations", a, firstKey, firstInput, 201); !bytes.Equal(got, firstBody) {
		t.Fatal("create retry changed response")
	}
	var first, second conversations.Conversation
	if err = json.Unmarshal(firstBody, &first); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(req("POST", "conversations", a, uuid.NewString(), map[string]string{"title": "Код", "memory_mode": "isolated"}, 201), &second); err != nil {
		t.Fatal(err)
	}
	mine := req("GET", "conversations", a, "", nil, 200)
	if bytes.Contains(mine, []byte(first.ID)) || bytes.Contains(mine, []byte(second.ID)) {
		t.Fatal("empty draft was visible")
	}
	req("GET", "conversations/"+first.ID, b, "", nil, 404)
	assertWorkspaceFullAccess(t, req, a, b, first.ID)
	client := uuid.NewString()
	send := func(chat conversations.Conversation, token, id, text string, want int) []byte {
		return req("POST", "conversations/"+chat.ID+"/turns", token, "",
			map[string]any{"client_message_id": id, "text": text, "expected_generation": chat.Generation}, want)
	}
	req("POST", "conversations/"+first.ID+"/turns", a, "", map[string]any{"client_message_id": client, "text": "fixture", "expected_generation": first.Generation, "skill_refs": []map[string]string{{"kind": "tool", "id": "missing"}}}, 409)
	req("GET", "conversations/"+first.ID+"/turns/by-client/"+client, a, "", nil, 404)
	send(first, b, client, "foreign", 404)
	send(first, a, client, "first request", 202)
	send(first, a, client, "first request", 202)
	send(first, a, client, "different text", 409)
	send(second, a, uuid.NewString(), "second request", 202)
	for _, item := range []struct{ id, text, other string }{{first.ID, "first request", "second request"}, {second.ID, "second request", "first request"}} {
		until := time.Now().Add(4 * time.Second)
		for {
			data := req("GET", "conversations/"+item.id, a, "", nil, 200)
			if strings.Contains(string(data), "Reply: "+item.text) {
				var view struct{ Messages []conversations.Message }
				if json.Unmarshal(data, &view) != nil || len(view.Messages) != 2 || strings.Contains(string(data), item.other) {
					t.Fatalf("invalid history %s", data)
				}
				break
			}
			if time.Now().After(until) {
				t.Fatalf("reply missing: %s", data)
			}
			time.Sleep(45 * time.Millisecond)
		}
	}
	if !bytes.Contains(req("GET", "conversations", a, "", nil, 200), []byte(first.ID)) {
		t.Fatal("accepted draft did not become visible")
	}
	if bytes.Contains(req("GET", "conversations", b, "", nil, 200), []byte(first.ID)) {
		t.Fatal("admin saw personal conversation")
	}
	search := req("GET", "conversations?limit=1&q=%D0%9A%D0%90%D0%A0%D0%95%D0%9B%D0%98%D0%AF", a, "", nil, 200)
	if !bytes.Contains(search, []byte(first.ID)) || bytes.Contains(search, []byte(second.ID)) {
		t.Fatalf("Unicode title search: %s", search)
	}

	var firstResult struct{ Messages []conversations.Message }
	if decodeErr := json.Unmarshal(req("GET", "conversations/"+first.ID, a, "", nil, 200), &firstResult); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	messageID := firstResult.Messages[1].ID
	rememberPath := "conversations/" + first.ID + "/messages/" + messageID + "/remember"
	req("POST", rememberPath, b, "", map[string]bool{"confirm_account_export": true}, 404)
	req("POST", rememberPath, a, "", map[string]bool{"confirm_account_export": false}, 400)
	saved := req("POST", rememberPath, a, "", map[string]bool{"confirm_account_export": true}, 200)
	if replay := req("POST", rememberPath, a, "", map[string]bool{"confirm_account_export": true}, 200); !bytes.Equal(replay, saved) {
		t.Fatal("bookmark duplicated")
	}
	var held conversations.Turn
	if decodeErr := json.Unmarshal(send(second, a, uuid.NewString(), "hold-request", 202), &held); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	send(second, a, uuid.NewString(), "another active request", 409)
	req("PATCH", "conversations/"+second.ID, a, uuid.NewString(), map[string]any{"version": second.Version, "archived": true}, 409)
	req("POST", "conversations/"+second.ID+"/turns/"+held.ID+"/cancel", a, "", map[string]any{"expected_generation": second.Generation}, 200)
	thirdRequest := uuid.NewString()
	req("POST", "conversations/"+first.ID+"/turns", a, "", map[string]any{
		"client_message_id": thirdRequest, "text": "apply style", "expected_generation": first.Generation,
		"skill_refs": []map[string]string{{"kind": "instruction", "id": "fixture-style"}, {"kind": "tool", "id": "datetime"}},
	}, 202)
	until := time.Now().Add(4 * time.Second)
	for {
		latest := req("GET", "conversations/"+first.ID, a, "", nil, 200)
		if bytes.Contains(latest, []byte("with instruction")) {
			break
		}
		if time.Now().After(until) {
			t.Fatalf("selected instruction not executed: %s", latest)
		}
		time.Sleep(45 * time.Millisecond)
	}
	assertWorkspaceStream(t, server, a, b, func(waitChanged func(), bind func(string, uint64) string, privateResult func() workspacePrivateFrame) {
		send(first, a, uuid.NewString(), "ask-fixture", 202)
		waitChanged()
		var prompt workspacePrompt
		until := time.Now().Add(5 * time.Second)
		for prompt.ID == "" && time.Now().Before(until) {
			var view struct{ Prompts []workspacePrompt }
			data := req("GET", "conversations/"+first.ID, a, "", nil, 200)
			if decodeErr := json.Unmarshal(data, &view); decodeErr != nil {
				t.Fatal(decodeErr)
			}
			if len(view.Prompts) != 0 {
				prompt = view.Prompts[0]
			} else {
				time.Sleep(45 * time.Millisecond)
			}
		}
		if prompt.Question != "Which mode?" || len(prompt.Choices) != 2 {
			t.Fatalf("clarification unavailable: %+v", prompt)
		}
		path := "conversations/" + first.ID + "/turns/" + prompt.Turn + "/prompts/" + prompt.ID + "/answer"
		input := map[string]any{"generation": prompt.Generation, "choice": "1"}
		req("POST", path, b, uuid.NewString(), input, 404)
		session, _ := getToken("alice")
		key := uuid.NewString()
		answer := req("POST", path, session, key, input, 200)
		if retry := req("POST", path, session, key, input, 200); !bytes.Equal(answer, retry) {
			t.Fatal("typed answer did not replay")
		}
		req("POST", path, a, uuid.NewString(), input, 409)
		until = time.Now().Add(4 * time.Second)
		for {
			data := req("GET", "conversations/"+first.ID, a, "", nil, 200)
			if bytes.Contains(data, []byte("Clarification received")) {
				break
			}
			if time.Now().After(until) {
				t.Fatalf("clarification result missing: %s", data)
			}
			time.Sleep(45 * time.Millisecond)
		}
		viewProof = bind(importedChat.ID, importedChat.Generation)
		privatePath := "conversations/" + importedChat.ID + "/private-output"
		privateBody := map[string]string{"execution": workspacePrivateExecution}
		items := req("GET", privatePath, a, "", nil, 200)
		if !bytes.Contains(items, []byte(workspacePrivateExecution)) || bytes.Contains(items, []byte("local private output fixture")) {
			t.Fatal("private listing failed to return metadata only")
		}
		req("POST", privatePath, b, "", privateBody, 404)
		independent, _ := getToken("alice")
		req("POST", privatePath, independent, "", privateBody, 403)
		if reply := req("POST", privatePath, a, "", privateBody, 204); len(reply) != 0 {
			t.Fatal("private body leaked into HTTP")
		}
		if frame := privateResult(); frame.Stdout != workspacePrivateFixture || frame.Proof != viewProof || frame.Conversation != importedChat.ID {
			t.Fatal("private result failed to reach the original view")
		}
		req("POST", privatePath, a, "", privateBody, 409)
		if history := req("GET", "conversations/"+importedChat.ID, a, "", nil, 200); bytes.Contains(history, []byte("local private output fixture")) {
			t.Fatal("private content in durable history")
		}
		oldView := viewProof
		send(importedChat, a, uuid.NewString(), "remember-fixture", 202)
		readConsent := func(wantPreview bool) workspacePrompt {
			t.Helper()
			deadline := time.Now().Add(4 * time.Second)
			for time.Now().Before(deadline) {
				var snapshot struct{ Prompts []workspacePrompt }
				data := req("GET", "conversations/"+importedChat.ID, a, "", nil, 200)
				if decodeErr := json.Unmarshal(data, &snapshot); decodeErr != nil {
					t.Fatal(decodeErr)
				}
				for _, item := range snapshot.Prompts {
					if item.Kind == "confirmation" && (item.Nonce != "") == wantPreview {
						return item
					}
				}
				time.Sleep(45 * time.Millisecond)
			}
			t.Fatalf("confirmation preview=%t missing", wantPreview)
			return workspacePrompt{}
		}
		original := readConsent(true)
		if !strings.Contains(original.Preview, "workspace approved fixture") {
			t.Fatal("origin preview missing intent")
		}
		consentPath := "conversations/" + importedChat.ID + "/turns/" + original.Turn + "/prompts/" + original.ID
		viewProof = ""
		hidden := readConsent(false)
		if hidden.Preview != "" || hidden.Operation != "" || len(hidden.Fingerprint) != 0 {
			t.Fatal("other view received consent data")
		}
		bind(first.ID, first.Generation)
		viewProof = oldView
		old := map[string]any{"generation": original.Generation, "decision": "approve", "operation": original.Operation, "nonce": original.Nonce, "fingerprint": original.Fingerprint}
		req("POST", consentPath+"/decision", a, uuid.NewString(), old, 403)
		req("POST", privatePath, a, "", privateBody, 403)
		viewProof = bind(importedChat.ID, importedChat.Generation)
		req("POST", consentPath+"/reissue", a, uuid.NewString(), map[string]any{"generation": original.Generation}, 200)
		newPrompt := readConsent(true)
		if newPrompt.Nonce == original.Nonce {
			t.Fatal("reissue did not rotate nonce")
		}
		req("POST", consentPath+"/decision", a, uuid.NewString(), old, 400)
		approve := map[string]any{"generation": newPrompt.Generation, "decision": "approve", "operation": newPrompt.Operation, "nonce": newPrompt.Nonce, "fingerprint": newPrompt.Fingerprint}
		confirmKey := uuid.NewString()
		req("POST", consentPath+"/decision", a, confirmKey, approve, 200)
		req("POST", consentPath+"/decision", a, confirmKey, approve, 200)
		at := time.Now().Add(4 * time.Second)
		for {
			facts, checkErr := accounts.SearchFactsByUser(ctx, alice.ID, "workspace approved fixture", 10)
			if checkErr != nil {
				t.Fatal(checkErr)
			}
			if len(facts) == 1 && facts[0].Content == "workspace approved fixture" {
				break
			}
			if time.Now().After(at) {
				t.Fatalf("expected one approved memory fact, got %d", len(facts))
			}
			time.Sleep(45 * time.Millisecond)
		}
		viewProof = ""

	})
	req("PATCH", "conversations/"+first.ID, a, uuid.NewString(), map[string]any{"version": first.Version, "archived": true}, 200)
	if active := req("GET", "conversations?archived=false", a, "", nil, 200); bytes.Contains(active, []byte(first.ID)) {
		t.Fatal("archived chat in active list")
	}
	if archive := req("GET", "conversations?archived=true", a, "", nil, 200); !bytes.Contains(archive, []byte(first.ID)) {
		t.Fatal("archived chat missing")
	}

	fullServer := server
	server = New(Config{Store: accounts, AuthService: tokens, Workspace: ws, WorkspaceCompatibilityOnly: true, Logger: zap.NewNop()})
	req("GET", "conversations/"+importedChat.ID, a, "", nil, 200)
	req("GET", "conversations/"+first.ID, b, "", nil, 404)
	req("GET", "conversations", a, "", nil, 200)
	req("POST", "conversations/"+importedChat.ID+"/turns", a, "", nil, 404)
	server = fullServer

	send(first, a, uuid.NewString(), "archived", 409)
	otherSession, _ := getToken("alice")
	req("POST", "logout", a, "", map[string]any{}, 204)
	req("GET", "conversations/"+first.ID, a, "", nil, 401)
	req("GET", "conversations/"+first.ID, otherSession, "", nil, 200)
	refreshBody, _ := json.Marshal(map[string]string{"refresh_token": refresh})
	refreshRequest, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1/api/auth/refresh", bytes.NewReader(refreshBody))
	refreshRequest.Header.Set("Content-Type", "application/json")
	refreshResponse, err := server.app.Test(refreshRequest, 5000)
	if err != nil {
		t.Fatal(err)
	}
	refreshResponse.Body.Close()
	if refreshResponse.StatusCode != 401 {
		t.Fatalf("logged-out family refreshed: %d", refreshResponse.StatusCode)
	}

	newToken, err := tokens.RefreshToken(ctx, refresh)
	if err != nil {
		t.Fatal(err)
	}
	req("GET", "conversations/"+first.ID, newToken, "", nil, 401)
	alice.Disabled = true
	if updateErr := accounts.UpdateUser(ctx, alice); updateErr != nil {
		t.Fatal(updateErr)
	}
	req("GET", "conversations/"+first.ID, otherSession, "", nil, 401)
}

func assertWorkspaceStream(t *testing.T, server *Server, owner, other string, change func(func(), func(string, uint64) string, func() workspacePrivateFrame)) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.app.Shutdown()
	go func() { _ = server.app.Listener(listener) }()
	base := "http://" + listener.Addr().String()
	client := &http.Client{Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	ticket := func(token, origin string, want int) string {
		t.Helper()
		request, err := http.NewRequest(http.MethodPost, base+"/api/workspace/v1/stream-tickets", http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Origin", origin)
		res, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("ticket status %d want %d", res.StatusCode, want)
		}
		if want != 200 {
			return ""
		}
		var payload map[string]string
		if err := json.NewDecoder(res.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		return payload["ticket"]
	}
	connect := func(secret, origin string, want int) *websocket.Conn {
		t.Helper()
		dialer := websocket.Dialer{HandshakeTimeout: 3 * time.Second, Subprotocols: []string{workspaceProtocol, "ticket." + secret}}
		conn, response, err := dialer.Dial("ws"+strings.TrimPrefix(base, "http")+"/workspace-stream", http.Header{"Origin": []string{origin}})
		if response != nil {
			defer response.Body.Close()
		}
		if response == nil || response.StatusCode != want || (want == 101) != (err == nil) {
			t.Fatalf("workspace upgrade want %d: %v %v", want, response, err)
		}
		return conn
	}
	read := func(c *websocket.Conn, want string) {
		t.Helper()
		if err := c.SetReadDeadline(time.Now().Add(4 * time.Second)); err != nil {
			t.Fatal(err)
		}
		var message map[string]any
		if err := c.ReadJSON(&message); err != nil || message["type"] != want || (want == "ready" && len(message) != 1) || (want == "changed" && message["cursor"] == nil) {
			t.Fatalf("signal %v want %s: %v", message, want, err)
		}
	}
	ticket(owner, "http://foreign.example", 403)
	first := ticket(owner, base, 200)
	connect(first, "http://foreign.example", 403)
	a := connect(first, base, 101)
	defer a.Close()
	read(a, "ready")
	connect(first, base, 401)
	b := connect(ticket(other, base, 200), base, 101)
	defer b.Close()
	read(b, "ready")
	bind := func(conn *websocket.Conn, id string, generation uint64) string {
		t.Helper()
		request := uuid.NewString()
		if err := conn.WriteJSON(map[string]any{"type": "view", "conversation": id, "generation": generation, "request": request}); err != nil {
			t.Fatal(err)
		}
		if err := conn.SetReadDeadline(time.Now().Add(4 * time.Second)); err != nil {
			t.Fatal(err)
		}
		for {
			var reply map[string]any
			if err := conn.ReadJSON(&reply); err != nil {
				t.Fatal(err)
			}
			if reply["type"] == "private_result" {
				t.Fatal("unexpected private output before view bind")
			}
			if reply["type"] == "view" && reply["request"] == request {
				proof, _ := reply["proof"].(string)
				if proof == "" {
					t.Fatal("view proof absent")
				}
				return proof
			}
		}
	}
	mirror := connect(ticket(owner, base, 200), base, 101)
	defer mirror.Close()
	read(mirror, "ready")
	change(func() { read(a, "changed") }, func(id string, generation uint64) string {
		bind(mirror, id, generation)
		return bind(a, id, generation)
	}, func() workspacePrivateFrame {
		t.Helper()
		for {
			var frame workspacePrivateFrame
			if err := a.ReadJSON(&frame); err != nil {
				t.Fatal(err)
			}
			if frame.Type == "private_result" {
				return frame
			}
		}
	})
	if err := b.SetReadDeadline(time.Now().Add(350 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.ReadMessage(); err == nil {
		t.Fatal("another owner received a conversation signal")
	}
}

func assertWorkspaceRefresh(t *testing.T, server *Server) {
	t.Helper()
	post := func(path string, data map[string]string, want int) map[string]string {
		t.Helper()
		payload, _ := json.Marshal(data)
		req, _ := http.NewRequest(http.MethodPost, "http://127.0.0.1/api/workspace/v1/auth/"+path, bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		res, err := server.app.Test(req, 5000)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("%s: got %d want %d", path, res.StatusCode, want)
		}
		if want != 200 {
			return nil
		}
		var out map[string]json.RawMessage
		if err = json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		tokenSet := make(map[string]string)
		for _, key := range []string{"access_token", "refresh_token"} {
			var value string
			if err = json.Unmarshal(out[key], &value); err != nil || value == "" {
				t.Fatalf("missing %s", key)
			}
			tokenSet[key] = value
		}
		return tokenSet
	}
	initial := post("login", map[string]string{"username": "alice", "password": "workspace-fixture"}, 200)
	rt := initial["refresh_token"]
	next := post("refresh", map[string]string{"refresh_token": rt}, 200)
	if next["refresh_token"] == rt {
		t.Fatal("refresh did not rotate")
	}
	retry := post("refresh", map[string]string{"refresh_token": rt}, 200)
	if retry["refresh_token"] != next["refresh_token"] {
		t.Fatal("refresh retry did not return same successor")
	}
	latest := post("refresh", map[string]string{"refresh_token": next["refresh_token"]}, 200)
	post("refresh", map[string]string{"refresh_token": rt}, 401)
	post("refresh", map[string]string{"refresh_token": latest["refresh_token"]}, 401)
}

func assertWorkspaceFullAccess(t *testing.T, req func(string, string, string, string, any, int) []byte, owner, other, sibling string) {
	t.Helper()
	var draft conversations.Conversation
	created := req("POST", "conversations", owner, uuid.NewString(), map[string]any{"title": "Access test", "full_access": true}, 201)
	if err := json.Unmarshal(created, &draft); err != nil || draft.FullAccess {
		t.Fatal("creation granted access", err)
	}
	path, key := "conversations/"+draft.ID, uuid.NewString()
	enable := map[string]any{"version": draft.Version, "full_access": true}
	req("PATCH", path, other, uuid.NewString(), enable, 404)
	req("PATCH", path, owner, "", enable, 400)
	req("PATCH", path, owner, uuid.NewString(), map[string]any{"version": draft.Version, "full_access": true, "title": "mixed update"}, 400)
	req("PATCH", path, owner, uuid.NewString(), map[string]any{"version": draft.Version, "full_access": "true"}, 400)
	response := req("PATCH", path, owner, key, enable, 200)
	if !bytes.Contains(response, []byte(`"full_access":true`)) || !bytes.Equal(response, req("PATCH", path, owner, key, enable, 200)) {
		t.Fatal("enabled draft response changed on retry")
	}
	if !bytes.Contains(req("GET", path, owner, "", nil, 200), []byte(`"full_access":true`)) ||
		bytes.Contains(req("GET", "conversations/"+sibling, owner, "", nil, 200), []byte(`"full_access":true`)) ||
		bytes.Contains(req("GET", "conversations", owner, "", nil, 200), []byte(draft.ID)) {
		t.Fatal("grant escaped the private draft or published it")
	}
	disable := map[string]any{"version": draft.Version + 1, "full_access": false}
	req("PATCH", path, owner, key, disable, 409)
	req("PATCH", path, owner, uuid.NewString(), enable, 409)
	req("PATCH", path, owner, uuid.NewString(), disable, 200)
	req("PATCH", path, owner, key, enable, 200)
	if bytes.Contains(req("GET", path, owner, "", nil, 200), []byte(`"full_access":true`)) {
		t.Fatal("old activation replay restored access")
	}
}
