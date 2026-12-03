// Package transcription provides audio transcription via external APIs.
package transcription

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
)

// MaxAudioBytes is the transcription payload cap (Whisper-compatible APIs
// accept 25 MB; guard with headroom for the multipart envelope).
const MaxAudioBytes = 24 * 1024 * 1024

// Provider transcribes audio data to text.
type Provider interface {
	Transcribe(ctx context.Context, audio []byte, format string) (string, error)
}

// OpenAI implements Provider using OpenAI's Whisper API. Any
// Whisper-compatible endpoint works via baseURL (groq, whisper.cpp servers,
// Azure-style gateways): it must expose POST {baseURL}/audio/transcriptions.
type OpenAI struct {
	apiKey     string
	model      string
	httpClient *http.Client
	baseURL    string
}

// NewOpenAI creates a Whisper transcription provider. Empty baseURL defaults
// to https://api.openai.com/v1; empty model defaults to whisper-1.
func NewOpenAI(apiKey, model, baseURL string, httpClient *http.Client) *OpenAI {
	if model == "" {
		model = "whisper-1"
	}
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	return &OpenAI{
		apiKey:     apiKey,
		model:      model,
		httpClient: httpClient,
		baseURL:    strings.TrimSuffix(baseURL, "/"),
	}
}

// Transcribe uploads the audio (with a format-derived extension) to the
// configured Whisper-compatible endpoint and returns the transcribed text.
func (o *OpenAI) Transcribe(ctx context.Context, audio []byte, format string) (string, error) {
	if len(audio) > MaxAudioBytes {
		return "", fmt.Errorf("audio too large for transcription: %d bytes (max %d)", len(audio), MaxAudioBytes)
	}
	if format == "" {
		format = "ogg"
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	part, err := writer.CreateFormFile("file", "audio."+format)
	if err != nil {
		return "", fmt.Errorf("creating form file: %w", err)
	}
	if _, werr := part.Write(audio); werr != nil {
		return "", fmt.Errorf("writing audio data: %w", werr)
	}

	if werr := writer.WriteField("model", o.model); werr != nil {
		return "", fmt.Errorf("writing model field: %w", werr)
	}
	if werr := writer.Close(); werr != nil {
		return "", fmt.Errorf("closing multipart writer: %w", werr)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.baseURL+"/audio/transcriptions", &body)
	if err != nil {
		return "", fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+o.apiKey)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	resp, err := requestClient(o.httpClient, ctx).Do(req)
	if err != nil {
		return "", fmt.Errorf("transcription request: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck // read-only body

	var reader io.Reader = resp.Body
	if hasRequestGuard(ctx) {
		reader = io.LimitReader(resp.Body, (1<<20)+1)
	}
	respBody, err := io.ReadAll(reader)
	if hasRequestGuard(ctx) && len(respBody) > 1<<20 {
		return "", errGuardedTranscription
	}
	if err != nil {
		return "", fmt.Errorf("reading response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		if hasRequestGuard(ctx) {
			return "", &responseError{status: resp.StatusCode, cause: errGuardedTranscription}
		}
		return "", &responseError{status: resp.StatusCode, cause: fmt.Errorf("transcription API error %d: %s", resp.StatusCode, string(respBody))}
	}

	var result struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return "", fmt.Errorf("parsing response: %w", err)
	}

	return result.Text, nil
}
