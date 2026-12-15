package channelmgr

import (
	"context"
	"io"
	"net/http"
	"path"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/channel/telegram"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/storage"
	"go.uber.org/zap"
)

type reconnectStore struct {
	storage.Repository
	instances []domain.ChannelInstance
}

func (s reconnectStore) ListChannelInstances(context.Context) ([]domain.ChannelInstance, error) {
	return s.instances, nil
}

func reconnectReply(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func reconnectHandler(context.Context, channel.IncomingMessage) (string, error) {
	return "", nil
}

func reconnectInstance() domain.ChannelInstance {
	return domain.ChannelInstance{ID: "test-tg", Type: domain.ChannelTypeTelegram, Source: domain.ChannelSourceConfig, Enabled: true}
}

func reconnectManager(transport businessRuntimeTransport, instances ...domain.ChannelInstance) *Manager {
	return New(Config{Store: reconnectStore{instances: instances}, ConfigToken: "7:test",
		HTTPClient: &http.Client{Transport: transport}, Logger: zap.NewNop()})
}

const reconnected = `{"ok":true,"result":{"id":7,"username":"fixture_bot","active_usernames":["fixture_bot"]}}`

func TestTelegramReconnectFromBootToPolling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var checks, menus, polls, registrations atomic.Int32
		inst := reconnectInstance()
		web := domain.ChannelInstance{ID: "web", Type: domain.ChannelTypeWeb, Enabled: true}
		m := reconnectManager(func(r *http.Request) (*http.Response, error) {
			switch path.Base(r.URL.Path) {
			case "getMe":
				switch checks.Add(1) {
				case 1:
					<-r.Context().Done() // the same 10-second timeout seen at startup
					return nil, r.Context().Err()
				case 2:
					return reconnectReply(503, ""), nil
				case 3:
					return reconnectReply(429, `{"ok":false,"parameters":{"retry_after":9}}`), nil
				}
				return reconnectReply(200, reconnected), nil
			case "setMyCommands":
				menus.Add(1)
				return reconnectReply(200, `{"ok":true,"result":true}`), nil
			case "getUpdates":
				polls.Add(1)
				<-r.Context().Done()
				return nil, r.Context().Err()
			default:
				t.Error("unexpected Telegram request")
				return nil, context.Canceled
			}
		}, inst, web)
		m.SetCommandRegistrar(func(*telegram.Channel) { registrations.Add(1) })
		defer m.StopAll()
		if err := m.StartAll(t.Context(), reconnectHandler); err != nil {
			t.Fatal(err)
		}
		if m.IsRunning(inst.ID) || !m.IsRunning(web.ID) || len(m.RunningIDs()) != 1 || checks.Load() != 1 {
			t.Fatal("pending identity was published or blocked the other channel")
		}
		if err := m.AddInstance(t.Context(), inst); err == nil {
			t.Fatal("duplicate startup accepted")
		}
		for _, delay := range []time.Duration{time.Second, 2 * time.Second, 9 * time.Second} {
			synctest.Wait()
			before := checks.Load()
			time.Sleep(delay - time.Millisecond)
			synctest.Wait()
			if checks.Load() != before || m.IsRunning(inst.ID) {
				t.Fatal("retried too early")
			}
			time.Sleep(time.Millisecond)
			synctest.Wait()
			if checks.Load() != before+1 {
				t.Fatalf("wrong retry count after %v: %d", delay, checks.Load())
			}
		}
		if !m.IsRunning(inst.ID) || !m.IsRunning(web.ID) || registrations.Load() != 1 || polls.Load() != 1 || menus.Load() != 1 {
			t.Fatalf("recovery failed: live=%v registrations=%d polls=%d menus=%d", m.RunningIDs(), registrations.Load(), polls.Load(), menus.Load())
		}
	})
}

func TestTelegramReconnectStops(t *testing.T) {
	for _, reason := range []string{"disable", "delete", "remove token", "shutdown", "cancel", "invalid token", "invalid after timeout"} {
		t.Run(reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				inst := reconnectInstance()
				m := reconnectManager(func(*http.Request) (*http.Response, error) {
					n := calls.Add(1)
					if reason == "invalid token" || (reason == "invalid after timeout" && n > 1) {
						return reconnectReply(401, ""), nil
					}
					return nil, context.DeadlineExceeded
				}, inst)
				defer m.StopAll()
				if err := m.StartAll(ctx, reconnectHandler); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				want := int32(1)
				switch reason {
				case "disable":
					inst.Enabled = false
					if err := m.UpdateInstance(ctx, inst); err != nil {
						t.Fatal(err)
					}
				case "delete":
					m.StopInstance(inst.ID)
				case "remove token":
					m.UpdateConfigToken("")
				case "shutdown":
					m.StopAll()
				case "cancel":
					cancel()
				case "invalid after timeout":
					want = 2
				}
				time.Sleep(2 * time.Minute)
				synctest.Wait()
				if calls.Load() != want || m.IsRunning(inst.ID) || len(m.connecting) != 0 {
					t.Fatalf("attempts=%d, pending=%d", calls.Load(), len(m.connecting))
				}
			})
		})
	}
}

func TestTelegramReconnectReplacedDuringAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attempts, polls atomic.Int32
		inst := reconnectInstance()
		m := reconnectManager(func(r *http.Request) (*http.Response, error) {
			switch path.Base(r.URL.Path) {
			case "getMe":
				switch attempts.Add(1) {
				case 1:
					return nil, context.DeadlineExceeded
				case 2:
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				if !strings.HasPrefix(r.URL.Path, "/bot8:replacement/") {
					t.Error("retried a replaced token")
				}
				return reconnectReply(200, reconnected), nil
			case "setMyCommands":
				return reconnectReply(200, `{"ok":true,"result":true}`), nil
			case "getUpdates":
				polls.Add(1)
				<-r.Context().Done()
			}
			return nil, context.Canceled
		})
		defer m.StopAll()
		if err := m.StartAll(t.Context(), reconnectHandler); err != nil {
			t.Fatal(err)
		}
		request, endRequest := context.WithCancel(t.Context())
		if err := m.AddInstance(request, inst); err != nil {
			t.Fatal(err)
		}
		endRequest()
		time.Sleep(time.Second)
		synctest.Wait()
		if attempts.Load() != 2 {
			t.Fatal("request cancellation killed reconnect")
		}
		start := time.Now()
		m.UpdateConfigToken("8:replacement")
		synctest.Wait()
		if time.Since(start) != 0 || !m.IsRunning(inst.ID) || attempts.Load() != 3 || polls.Load() != 1 {
			t.Fatal("replacement did not cancel old probe and take over immediately")
		}
	})
}
