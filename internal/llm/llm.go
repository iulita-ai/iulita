package llm

import (
	"context"
	"encoding/json"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
)

// ToolDefinition describes a tool that the LLM can invoke.
type ToolDefinition struct {
	Name        string
	Description string
	InputSchema json.RawMessage
}

// ToolCall represents a tool invocation requested by the LLM.
type ToolCall struct {
	ID    string
	Name  string
	Input json.RawMessage
}

// ToolResult carries the outcome of a tool execution back to the LLM.
type ToolResult struct {
	ToolCallID            string
	Content               string
	IsError               bool
	PendingApproval       bool                        // tool has not executed; never treat this as success
	Terminal              bool                        `json:"-"` // trusted native operation ends this turn, including errors
	Verbatim              bool                        `json:"-"` // skip mutating postprocessing; never from provider text
	Diagnostic            *diagnostics.Result         `json:"-"` // host-owned facts; never a model/provider field
	Observation           *diagnostics.Observation    `json:"-"` // original timing/identity retained across dedup
	ModelOutputRevalidate func(context.Context) error `json:"-"` // native-only sharing authority, never a provider field
}

// ToolExchange records one round of tool use: the assistant's response
// (text + tool calls) and the corresponding execution results.
type ToolExchange struct {
	AssistantText string
	ToolCalls     []ToolCall
	Results       []ToolResult
	// ReasoningContent is the model's chain-of-thought for this turn. It is
	// provider-specific (DeepSeek thinking-mode REQUIRES it to be replayed on
	// assistant tool-call turns); providers that don't use it leave it empty.
	ReasoningContent string
	// ProfileID records the origin of an in-memory tool round.
	ProfileID string
}

// ImageAttachment holds raw image data to send to the LLM.
type ImageAttachment struct {
	Data      []byte
	MediaType string // e.g. "image/jpeg", "image/png"
}

// DocumentAttachment holds a file to send to the LLM (PDF, text, etc.).
type DocumentAttachment struct {
	Data     []byte
	MimeType string // e.g. "application/pdf", "text/plain"
	Filename string
}

// Request is the input to an LLM provider.
type Request struct {
	PinnedProfile bool // engine-selected profile, never an explicit user override
	// MaxOutputTokens is an optional hard per-request output ceiling, including
	// reasoning. Zero preserves the provider/profile default; negative is invalid.
	MaxOutputTokens int64
	// SingleAttempt prohibits retries, classification and cross-provider fallback
	// when one pre-reserved budget and one provider consent cover this invocation.
	SingleAttempt bool
	// BeforeRequest is trusted local authority revalidation immediately before
	// each HTTP transport admission. It is never serialized to a provider.
	BeforeRequest func(context.Context) error `json:"-"`
	// StaticSystemPrompt contains the stable portion of the system prompt
	// (base instructions, skill system prompts) that is eligible for
	// provider-side caching. Claude uses cache_control: ephemeral on this
	// block. Other providers simply prepend it to SystemPrompt.
	StaticSystemPrompt string
	SystemPrompt       string
	History            []domain.ChatMessage
	Message            string
	Images             []ImageAttachment    // images attached to current message
	Documents          []DocumentAttachment // documents attached to current message
	Tools              []ToolDefinition     // available tools
	ToolExchanges      []ToolExchange       // accumulated tool use rounds in the current turn
	ThinkingBudget     int64                // extended thinking budget in tokens (0 = disabled)
	ForceTool          string               // if set, force the LLM to use this specific tool
	RequireToolOutcome bool                 // caller verifies the required tool's actual outcome
	RouteHint          string               // optional: routing hint for provider selection
	// ProfileID is an explicit model profile reference, independent of legacy hints.
	ProfileID string
	// CacheScope opts a stateless request into response caching. Private chat,
	// history, attachments and tool exchanges are never response-cached.
	CacheScope string
	// CacheIdentity binds an opt-in cache entry to resolved model settings/revision.
	CacheIdentity string
	Role          string
	// RoutingSnapshot pins the entire policy for one conversational/tool turn.
	RoutingSnapshot *ProfileSnapshot
	ChatID          string
	UserID          string
	Operation       string
	PolicyRevision  uint64
}

// Usage tracks token consumption for a single LLM call.
type Usage struct {
	InputTokens              int64
	OutputTokens             int64
	CacheReadInputTokens     int64
	CacheCreationInputTokens int64
}

// TotalInputTokens includes cached context; discounts affect cost, not context
// capacity or the amount of work consumed from a shared agent token budget.
func (u Usage) TotalInputTokens() int64 {
	return u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
}

// Response is the output from an LLM provider.
type Response struct {
	LegacyVisibleHandoff bool // router-authorized Claude-to-Haiku visible-only transition
	Content              string
	ToolCalls            []ToolCall // non-empty when the LLM wants to use tools
	Usage                Usage
	Model                string // actual model used (populated by provider)
	Provider             string // provider name (populated by provider)
	RequestedModel       string
	ModelVerified        bool // actual model identity was present in the provider response
	ProfileID            string
	Role                 string
	PolicyRevision       uint64
	FinishReason         string
	Cached               bool // local response-cache hit; Usage is zero for this invocation
	UsageObserved        bool // an attempt observer already published this usage
	UsageReported        bool // upstream supplied usage, including a legitimate zero
	// ReasoningContent is the model's chain-of-thought, when the provider
	// exposes it separately from Content (e.g. DeepSeek thinking mode). It is
	// never streamed to the user; it is threaded back via ToolExchange so
	// providers that mandate replaying it on tool-call turns don't error.
	ReasoningContent string
}

// FullSystemPrompt returns the combined system prompt for providers that don't
// support caching. It concatenates StaticSystemPrompt and SystemPrompt.
func (r Request) FullSystemPrompt() string {
	if r.StaticSystemPrompt == "" {
		return r.SystemPrompt
	}
	if r.SystemPrompt == "" {
		return r.StaticSystemPrompt
	}
	return r.StaticSystemPrompt + "\n\n" + r.SystemPrompt
}

// Provider abstracts an LLM backend.
type Provider interface {
	Complete(ctx context.Context, req Request) (Response, error)
}

// StreamCallback is called with incremental text chunks during streaming.
type StreamCallback func(chunk string)

// StreamingProvider extends Provider with streaming support.
type StreamingProvider interface {
	Provider
	CompleteStream(ctx context.Context, req Request, callback StreamCallback) (Response, error)
}
