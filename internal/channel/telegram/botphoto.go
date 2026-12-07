package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	_ "image/png" // dashboard uploads also accept PNG
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"time"
)

// ErrPhotoRejected means the update failed before dispatch or Telegram declined it.
var ErrPhotoRejected = errors.New("telegram profile photo rejected")

// PhotoRetryError reports a definitive, temporary refusal before an upload was applied.
type PhotoRetryError struct{ After time.Duration }

func (e *PhotoRetryError) Error() string {
	return fmt.Sprintf("Telegram avatar update busy, retry in %s", e.After)
}
func (e *PhotoRetryError) Unwrap() error { return ErrPhotoRejected }

const maxBotPhotoBytes = 5 << 20

func botPhotoJPEG(data []byte) ([]byte, error) {
	if len(data) == 0 || len(data) > maxBotPhotoBytes {
		return nil, fmt.Errorf("%w: expected an image up to 5 MB", ErrPhotoRejected)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") || cfg.Width < 1 || cfg.Height < 1 ||
		cfg.Width > 4096 || cfg.Height > 4096 || cfg.Width*cfg.Height > 4<<20 {
		return nil, fmt.Errorf("%w: expected JPEG or PNG up to four megapixels and 4096 pixels per side", ErrPhotoRejected)
	}
	if format == "jpeg" {
		return data, nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid PNG", ErrPhotoRejected)
	}
	opaque := image.NewRGBA(img.Bounds())
	draw.Draw(opaque, opaque.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(opaque, opaque.Bounds(), img, img.Bounds().Min, draw.Over)
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, opaque, &jpeg.Options{Quality: 92}); err != nil || encoded.Len() > maxBotPhotoBytes {
		return nil, fmt.Errorf("%w: unable to produce a JPEG under 5 MB", ErrPhotoRejected)
	}
	return encoded.Bytes(), nil
}

// SetBotPhoto uploads an InputProfilePhotoStatic (Telegram requires a fresh JPEG).
func (c *Channel) SetBotPhoto(ctx context.Context, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	photo, err := botPhotoJPEG(data)
	if err != nil {
		return err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err = form.WriteField("photo", `{"type":"static","photo":"attach://photo_file"}`); err != nil {
		return ErrPhotoRejected
	}
	part, err := form.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="photo_file"; filename="avatar.jpg"`},
		"Content-Type":        {"image/jpeg"},
	})
	if err != nil {
		return ErrPhotoRejected
	}
	if _, err = part.Write(photo); err != nil || form.Close() != nil {
		return ErrPhotoRejected
	}

	api := "https://api.telegram.org/bot" + c.bot.Token() + "/"
	if c.testEnvironment {
		api += "test/"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+"setMyProfilePhoto", &body)
	if err != nil || ctx.Err() != nil {
		return ErrPhotoRejected
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	// Transport errors can include the token-bearing URL and proxy responses may echo it.
	unacknowledged := errors.New("telegram profile photo update was not acknowledged")
	if err != nil {
		return unacknowledged
	}
	defer resp.Body.Close() //nolint:errcheck // response body is bounded
	var result struct {
		OK         bool `json:"ok"`
		Result     bool `json:"result"`
		ErrorCode  int  `json:"error_code"`
		Parameters struct {
			RetryAfter int64 `json:"retry_after"`
		} `json:"parameters"`
	}
	reply, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(reply) > 4096 || json.Unmarshal(reply, &result) != nil {
		return unacknowledged
	}
	if resp.StatusCode == http.StatusOK && result.OK && result.Result {
		return nil
	}
	if !result.OK && result.ErrorCode == http.StatusTooManyRequests && resp.StatusCode == result.ErrorCode {
		// Treat any wait beyond a day as a day; the startup retry window is shorter.
		wait := min(max(result.Parameters.RetryAfter, 1), 86400)
		return &PhotoRetryError{After: time.Duration(wait) * time.Second}
	}
	if !result.OK && result.ErrorCode >= 400 && result.ErrorCode < 500 && result.ErrorCode == resp.StatusCode {
		return fmt.Errorf("%w (HTTP %d)", ErrPhotoRejected, resp.StatusCode)
	}
	return unacknowledged
}
