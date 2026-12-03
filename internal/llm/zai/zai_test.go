package zai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/iulita-ai/iulita/internal/llm"
)

func TestGLMToolProtocolAndObjectArguments(t *testing.T) {
	for _, model := range []string{"glm-5.3", "glm-5.4"} {
		t.Run(model, func(t *testing.T) {
			var body map[string]any
			servedModel := model + "-20261203"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				fmt.Fprintf(w, `{"model":%q,"choices":[{"message":{"reasoning_content":"private","tool_calls":[{"id":"call1","type":"function","function":{"name":"echo","arguments":{"value":"hi"}}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":20,"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":8}}}`, servedModel)
			}))
			defer srv.Close()
			p := New("key", model, 2048, srv.URL, srv.Client(), nil)
			res, err := p.Complete(context.Background(), llm.Request{Message: "hi", Tools: []llm.ToolDefinition{{Name: "echo"}}})
			if err != nil {
				t.Fatal(err)
			}
			thinking := body["thinking"].(map[string]any)
			if thinking["type"] != "enabled" || thinking["clear_thinking"] != true || body["reasoning_effort"] != "low" {
				t.Fatalf("thinking protocol: %v", body)
			}
			if _, ok := body["tool_choice"]; ok {
				t.Fatalf("GLM only supports auto tool choice: %v", body)
			}
			if body["model"] != model || res.Provider != "zai" || res.Model != servedModel || res.RequestedModel != model || res.FinishReason != "tool_calls" || !res.ModelVerified {
				t.Fatalf("identity: %+v", res)
			}
			if res.Usage.InputTokens != 12 || res.Usage.CacheReadInputTokens != 8 {
				t.Fatalf("cached input: %+v", res.Usage)
			}
			if len(res.ToolCalls) != 1 || string(res.ToolCalls[0].Input) != `{"value":"hi"}` {
				t.Fatalf("object arguments: %+v", res.ToolCalls)
			}
		})
	}
}

func TestGLMContinuationReplaysCurrentPrivateReasoning(t *testing.T) {
	for _, model := range []string{"glm-5.3", "glm-5.4"} {
		t.Run(model, func(t *testing.T) {
			var body map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				json.NewDecoder(r.Body).Decode(&body)
				io.WriteString(w, `{"choices":[{"message":{"content":"done"},"finish_reason":"stop"}]}`)
			}))
			defer srv.Close()
			p := New("key", model, 2048, srv.URL, srv.Client(), nil)
			_, err := p.Complete(context.Background(), llm.Request{Message: "hi", ToolExchanges: []llm.ToolExchange{{ReasoningContent: "opaque exact", ToolCalls: []llm.ToolCall{{ID: "c", Name: "echo", Input: json.RawMessage(`{}`)}}, Results: []llm.ToolResult{{ToolCallID: "c", Content: "ok"}}}}})
			if err != nil {
				t.Fatal(err)
			}
			msgs := body["messages"].([]any)
			if msgs[1].(map[string]any)["reasoning_content"] != "opaque exact" {
				t.Fatalf("lost continuation: %v", body)
			}
		})
	}
}

func TestGLMUnsupportedConfigurationFailsBeforeHTTP(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer srv.Close()
	for _, model := range []string{"glm-5.3", "glm-5.4"} {
		for _, opts := range []Options{{Thinking: "disabled"}, {ReasoningEffort: "medium"}} {
			p := NewWithOptions("key", model, 2048, srv.URL, srv.Client(), nil, opts)
			if _, err := p.Complete(context.Background(), llm.Request{Message: "hi"}); err == nil {
				t.Fatalf("invalid forced-thinking configuration accepted for %s", model)
			}
		}
	}
	p := New("key", "glm-5.3", 2048, srv.URL, srv.Client(), nil)
	if _, err := p.Complete(context.Background(), llm.Request{Images: []llm.ImageAttachment{{Data: []byte("image")}}}); err == nil {
		t.Fatal("text-only GLM accepted image")
	}
	p = New("key", "glm-5.3-flash", 2048, srv.URL, srv.Client(), nil)
	if _, err := p.Complete(context.Background(), llm.Request{Message: "hi", ForceTool: "echo", Tools: []llm.ToolDefinition{{Name: "echo"}}}); err == nil {
		t.Fatal("unhonored required tool accepted")
	}
	if calls.Load() != 0 {
		t.Fatal("invalid request reached provider")
	}
}

func TestGLMStreamingObjectArgumentsAndPrivateReasoning(t *testing.T) {
	for _, model := range []string{"glm-5.3", "glm-5.4"} {
		t.Run(model, func(t *testing.T) {
			servedModel := model + "-20261203"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, "data: "+`{"model":%q,"choices":[{"delta":{"reasoning_content":"private","tool_calls":[{"index":0,"id":"c1","function":{"name":"echo","arguments":{"x":1}}}]},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n", servedModel)
			}))
			defer srv.Close()
			var visible strings.Builder
			p := New("key", model, 2048, srv.URL, srv.Client(), nil)
			res, err := p.CompleteStream(context.Background(), llm.Request{Message: "hi"}, func(s string) { visible.WriteString(s) })
			if err != nil {
				t.Fatal(err)
			}
			if visible.Len() != 0 || res.ReasoningContent != "private" || len(res.ToolCalls) != 1 || string(res.ToolCalls[0].Input) != `{"x":1}` || res.Model != servedModel || res.RequestedModel != model || !res.ModelVerified {
				t.Fatalf("stream: %+v visible=%s", res, visible.String())
			}
		})
	}
}

func TestGLMVisionCapabilitiesAndEncoding(t *testing.T) {
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		model  string
		vision bool
	}{{"glm-5.3", false}, {"glm-5.3-flash", true}, {"glm-5.4", true}} {
		t.Run(tc.model, func(t *testing.T) {
			var calls atomic.Int32
			var body struct {
				Model    string `json:"model"`
				Messages []struct {
					Role    string `json:"role"`
					Content []struct {
						Type     string `json:"type"`
						Text     string `json:"text"`
						ImageURL struct {
							URL string `json:"url"`
						} `json:"image_url"`
					} `json:"content"`
				} `json:"messages"`
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				fmt.Fprintf(w, `{"model":%q,"choices":[{"message":{"content":"done"},"finish_reason":"stop"}]}`, tc.model)
			}))
			defer srv.Close()
			p := New("key", tc.model, 2048, srv.URL, srv.Client(), nil)
			_, err := p.Complete(context.Background(), llm.Request{Message: "Describe this image", Images: []llm.ImageAttachment{{Data: encoded.Bytes(), MediaType: "image/png"}}})
			if !tc.vision {
				if err == nil || calls.Load() != 0 {
					t.Fatalf("text-only model accepted an image: calls=%d err=%v", calls.Load(), err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 || body.Model != tc.model || len(body.Messages) != 1 || body.Messages[0].Role != "user" || len(body.Messages[0].Content) != 2 {
				t.Fatalf("unexpected vision request: calls=%d body=%+v", calls.Load(), body)
			}
			parts := body.Messages[0].Content
			if parts[0].Type != "text" || parts[0].Text != "Describe this image" || parts[1].Type != "image_url" || parts[1].ImageURL.URL != "data:image/png;base64,"+base64.StdEncoding.EncodeToString(encoded.Bytes()) {
				t.Fatalf("image or prompt was not preserved: %+v", parts)
			}
		})
	}
}
