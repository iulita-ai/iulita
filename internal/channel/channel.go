package channel

import "context"

// ImageAttachment holds raw image data received from a channel.
type ImageAttachment struct {
	Data      []byte
	MediaType string // e.g. "image/jpeg", "image/png"
}

// DocumentAttachment holds a file received from a channel (PDF, text, etc.).
type DocumentAttachment struct {
	Data     []byte
	MimeType string // e.g. "application/pdf", "text/plain"
	Filename string
}

// AudioAttachment holds voice/audio data received from a channel.
type AudioAttachment struct {
	Data     []byte
	Format   string // e.g. "ogg", "mp3", "wav"
	Duration int    // duration in seconds (if known)
}

// LocationAttachment holds a geographic coordinate or venue received from a channel.
// A venue (Telegram "share venue") is a location with Title/Address set; Telegram
// guarantees a venue's embedded Location is never a live location.
type LocationAttachment struct {
	Latitude  float64 // decimal degrees, [-90, 90]
	Longitude float64 // decimal degrees, [-180, 180]
	Accuracy  float64 // horizontal accuracy in meters, 0 = unknown
	Title     string  // venue name when shared as a venue ("" for a plain pin)
	Address   string  // venue address when available ("" for a plain pin)
	Live      bool    // true when the sender started a live location
}

// IncomingMessage represents a message received from an input channel.
// TelegramTarget carries delivery coordinates, distinct from the conversation key.
type TelegramTarget struct {
	BotID      int64
	InstanceID string
	ChatID     int64
	ThreadID   int
	OwnerID    string
	Private    bool
}

// QuoteContext carries a selected source passage and its transport verification metadata.
type QuoteContext struct {
	Position        int
	SourceRich      bool
	Text            string
	SourceMessageID int
	SourceChatID    int64
	SourceThreadID  int
	Verified        bool
}

// IncomingMessage carries one transport-authenticated input and its host-only lifecycle.
type IncomingMessage struct {
	// Diagnostics captures trusted ingress authority across preprocessing and queues.
	Diagnostics *DiagnosticRequest `json:"-"`
	// SourceDiagnostics retains each native ingress lifecycle when bursts merge.
	SourceDiagnostics []*DiagnosticRequest `json:"-"`
	ChannelType       string
	// ProvenPrivateRoute is set by a trusted transport adapter after identity validation.
	ProvenPrivateRoute  bool
	ProfileTextEligible bool // Native, authored text without forwarded or quoted content.
	Quote               *QuoteContext
	ChatID              string
	UserID              string // platform-specific user ID (e.g., Telegram user_id)
	ResolvedUserID      string // iulita user UUID (set after user resolution)
	ChannelInstanceID   string // channel instance slug (e.g., "tg-config")
	UserName            string
	Text                string
	LanguageCode        string               // IETF language tag from the channel (e.g. "ru", "en")
	Locale              string               // channel-stored locale preference (BCP-47, e.g. "ru", "en")
	Images              []ImageAttachment    // nil for text-only messages
	Documents           []DocumentAttachment // nil for messages without files
	Audio               []AudioAttachment    // nil for messages without voice/audio
	Locations           []LocationAttachment // nil for messages without a shared location
	ClientMessageID     string               // Optional stable request ID for private web commands.
	MessageID           int                  // platform-specific message ID for reply threading
	RelatedMessageIDs   []int                // source IDs retained when a transport merges a burst
	Caps                ChannelCaps          // capabilities of the originating channel

	// TelegramFullAccessRevision is captured only on authenticated native ingress.
	// Zero (including after deserialization) always requires normal confirmations.
	TelegramFullAccessRevision int64 `json:"-"`
	// TelegramDirect marks a verified private message with no forwards or intermediary bots.
	TelegramDirect bool `json:"-"`
}

// MessageHandler is a callback invoked for each incoming message.
// It returns the response text to send back to the channel.
type MessageHandler func(ctx context.Context, msg IncomingMessage) (string, error)

// InputChannel receives messages from an external source and forwards them to a handler.
type InputChannel interface {
	Start(ctx context.Context, handler MessageHandler) error
}

// MessageSender sends proactive messages to a channel.
type MessageSender interface {
	SendMessage(ctx context.Context, chatID string, text string) error
}

// StreamingSender supports incremental message editing for streaming responses.
type StreamingSender interface {
	MessageSender
	// StartStream sends an initial placeholder message and returns functions to edit and finalize it.
	// editFn updates the message content; doneFn sends the final version.
	StartStream(ctx context.Context, chatID string, replyTo int) (editFn func(text string), doneFn func(text string), err error)
}

// BookmarkStreamingSender extends StreamingSender to attach a "remember" button
// to streamed responses. Channels that support this implement it alongside StreamingSender.
type BookmarkStreamingSender interface {
	StreamingSender
	// StartStreamWithBookmark is like StartStream but attaches a bookmark button
	// to the final message. userID is the iulita user UUID for scoping the saved fact.
	StartStreamWithBookmark(ctx context.Context, chatID string, replyTo int, userID string) (editFn func(text string), doneFn func(text string), err error)
}

// StatusNotifier sends processing status updates to a specific chat.
// Used for real-time feedback (thinking, skill execution) in web chat.
type StatusNotifier interface {
	NotifyStatus(ctx context.Context, chatID string, event StatusEvent) error
}

// StatusEvent represents a processing status update.
type StatusEvent struct {
	Type       string            `json:"type"` // "processing", "skill_start", "skill_done", "stream_start", "error", "locale_changed"
	SkillName  string            `json:"skill_name,omitempty"`
	Success    bool              `json:"success,omitempty"`
	DurationMs int64             `json:"duration_ms,omitempty"`
	Error      string            `json:"error,omitempty"`
	Data       map[string]string `json:"data,omitempty"` // extra payload (e.g. locale for locale_changed)
}

// UserResolver maps a channel-specific identity to an iulita user.
// Returns nil if the user is not found. Implementations may auto-create
// users when registration is enabled.
type UserResolver interface {
	ResolveUser(ctx context.Context, channelType, channelUserID, channelUsername string, chatID string) (userID string, err error)
}
