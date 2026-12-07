package channelmgr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/iulita-ai/iulita/internal/channel/telegram"
	"go.uber.org/zap"
)

func avatarPNG(t *testing.T, shade uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	img.SetRGBA(1, 1, color.RGBA{R: shade, A: 255})
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func avatarChannel(t *testing.T, testEnvironment bool, upload func(*http.Request) (*http.Response, error)) *telegram.Channel {
	t.Helper()
	client := &http.Client{Transport: businessRuntimeTransport(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			return avatarResponse(200, `{"ok":true,"result":{"id":7,"is_bot":true,"username":"Fixture_bot"}}`), nil
		case strings.HasSuffix(r.URL.Path, "/setMyProfilePhoto"):
			return upload(r)
		default:
			t.Fatalf("unexpected API method")
			return nil, nil
		}
	})}
	factory := telegram.New
	if testEnvironment {
		factory = telegram.NewTest
	}
	tg, err := factory("7:private-fixture", nil, nil, 0, client, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	return tg
}

func avatarResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestBrandedAvatarIdentityAndManualOverride(t *testing.T) {
	ctx := context.Background()
	storage := newTestManager(t).store
	bundled := avatarPNG(t, 100)
	cfg := Config{Store: storage, Logger: zap.NewNop(), BrandedAvatarUsername: "@fixture_bot",
		LoadBrandedAvatar: func() ([]byte, error) { return bundled, nil }}
	m := New(cfg)
	var uploads int
	tg := avatarChannel(t, false, func(r *http.Request) (*http.Response, error) {
		uploads++
		if _, ok := r.Context().Deadline(); !ok {
			t.Fatal("bot photo upload has no deadline")
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		var payload struct{ Type, Photo string }
		if err := json.Unmarshal([]byte(r.FormValue("photo")), &payload); err != nil || payload.Type != "static" || payload.Photo != "attach://photo_file" {
			t.Fatalf("incorrect InputProfilePhotoStatic: %+v", payload)
		}
		part, header, err := r.FormFile("photo_file")
		if err != nil {
			t.Fatal(err)
		}
		defer part.Close()
		decoded, err := jpeg.Decode(part)
		if header.Filename != "avatar.jpg" || header.Header.Get("Content-Type") != "image/jpeg" ||
			err != nil || decoded.Bounds() != image.Rect(0, 0, 16, 16) {
			t.Fatalf("invalid JPEG upload: %+v %v", header, err)
		}
		return avatarResponse(200, `{"ok":true,"result":true}`), nil
	})
	testBot := avatarChannel(t, true, nil)
	if !m.managesAvatar(tg) || m.managesAvatar(testBot) || New(Config{}).managesAvatar(tg) ||
		New(Config{BrandedAvatarUsername: "another_bot"}).managesAvatar(tg) {
		t.Fatal("unexpected target identity or transport")
	}
	auto := func() {
		t.Helper()
		if err := m.updateBrandedAvatar(ctx, tg, nil, false); err != nil {
			t.Fatal(err)
		}
	}
	auto()
	m = New(cfg) // simulate a restart with persisted SQLite state
	auto()
	if uploads != 1 {
		t.Fatalf("unchanged logo uploaded %d times", uploads)
	}
	bundled = avatarPNG(t, 125) // new release, user updates first using the dashboard
	m.running["fixture"] = &ManagedChannel{tg: tg}
	if err := m.SetBotPhoto(ctx, "fixture", avatarPNG(t, 150)); err != nil {
		t.Fatal(err)
	}
	m = New(cfg)
	auto()
	if uploads != 2 {
		t.Fatal("restart overwrote the custom photo")
	}
	bundled = avatarPNG(t, 175)
	auto()
	if uploads != 3 {
		t.Fatal("new bundled image was not applied")
	}
}

func TestBrandedAvatarFailureRecovery(t *testing.T) {
	ctx := context.Background()
	m := newTestManager(t)
	m.loadBrandedAvatar = func() ([]byte, error) { return avatarPNG(t, 1), nil }
	var uploads int
	tg := avatarChannel(t, false, func(r *http.Request) (*http.Response, error) {
		uploads++
		if uploads == 1 {
			return avatarResponse(429, `{"ok":false,"error_code":429,"description":"private-fixture"}`), nil
		}
		return nil, &url.Error{Op: "Post", URL: r.URL.String(), Err: errors.New("proxy failure")}
	})
	if err := m.updateBrandedAvatar(ctx, tg, nil, false); !errors.Is(err, telegram.ErrPhotoRejected) || strings.Contains(err.Error(), "private-fixture") {
		t.Fatalf("wrong rejection: %v", err)
	}
	if err := m.updateBrandedAvatar(ctx, tg, nil, false); err == nil || strings.Contains(err.Error(), "private-fixture") {
		t.Fatal("expected a safe, unacknowledged result on retry")
	}
	var busy *telegram.PhotoRetryError
	if err := m.updateBrandedAvatar(ctx, tg, nil, false); !errors.As(err, &busy) || uploads != 2 {
		t.Fatal("an uncertain upload replayed before the reservation expired")
	}
}

func TestBrandedAvatarStartupRetriesAfterTelegramThrottle(t *testing.T) {
	m := newTestManager(t)
	m.loadBrandedAvatar = func() ([]byte, error) { return avatarPNG(t, 22), nil }
	var uploads int
	tg := avatarChannel(t, false, func(*http.Request) (*http.Response, error) {
		uploads++
		if uploads == 1 {
			return avatarResponse(429, `{"ok":false,"error_code":429,"parameters":{"retry_after":2}}`), nil
		}
		return avatarResponse(200, `{"ok":true,"result":true}`), nil
	})
	start := time.Now()
	m.syncBrandedAvatar(context.Background(), tg)
	if uploads != 2 || time.Since(start) < 2*time.Second {
		t.Fatal("startup did not respect retry_after and recover")
	}
	m.syncBrandedAvatar(context.Background(), tg)
	if uploads != 2 {
		t.Fatal("confirmed version replayed on next startup")
	}
}
