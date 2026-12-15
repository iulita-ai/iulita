package channelmgr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/iulita-ai/iulita/internal/channel/telegram"
	"github.com/iulita-ai/iulita/internal/domain"
	"go.uber.org/zap"
)

func TestTelegramExplicitProxyHandlesBotAndPreservesApplicationRoute(t *testing.T) {
	var direct, proxied atomic.Int32
	appProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { direct.Add(1); w.WriteHeader(http.StatusBadGateway) }))
	defer appProxy.Close()
	tgProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != "api.telegram.org:443" {
			t.Errorf("expected bot CONNECT, got %s", r.Method)
		}
		proxied.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	appURL, err := url.Parse(appProxy.URL)
	if err != nil {
		t.Fatal(err)
	}
	base := appProxy.Client()
	base.Transport = &http.Transport{Proxy: http.ProxyURL(appURL)}
	m := New(Config{HTTPClient: base, TelegramProxyURL: tgProxy.URL, ConfigToken: "7:test", Logger: zap.NewNop()})
	t.Setenv("NO_PROXY", "*")
	_, err = m.createTelegramChannel(t.Context(), domain.ChannelInstance{ID: "tg-config", Source: domain.ChannelSourceConfig})
	if err == nil || !strings.Contains(err.Error(), "proxy CONNECT HTTP 503") || strings.Contains(err.Error(), "/bot") || strings.Contains(err.Error(), "7:test") || direct.Load() != 0 || proxied.Load() != 1 {
		t.Fatal("bot initialization failed to stay on its explicit proxy")
	}
	tgProxy.Close()
	_, err = m.createTelegramChannel(t.Context(), domain.ChannelInstance{ID: "tg-config", Source: domain.ChannelSourceConfig})
	if err == nil || direct.Load() != 0 {
		t.Fatal("unavailable Telegram proxy fell back to the app route")
	}
	resp, err := base.Get("http://fixture.invalid")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if direct.Load() != 1 || proxied.Load() != 1 {
		t.Fatal("application route was changed")
	}
}

func TestTelegramProxyPreservesPoliciesAndRejectsUnsupportedRoutes(t *testing.T) {
	redirect := errors.New("fixture redirect policy")
	base := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer base.Close()
	client := base.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return redirect }
	if original, err := telegram.NewHTTPClient(client, ""); original != client || err != nil {
		t.Fatal("empty override changed existing client")
	}
	if original, err := telegram.NewHTTPClient(nil, ""); original != nil || err != nil {
		t.Fatal("default client semantics changed")
	}
	clone, err := telegram.NewHTTPClient(client, "https://user:fixture@proxy.example:3128")
	if err != nil {
		t.Fatal(err)
	}
	rt, ok := clone.Transport.(*http.Transport)
	if !ok {
		t.Fatal("missing HTTP transport")
	}
	if clone == client || rt == client.Transport || clone.Timeout != client.Timeout || !errors.Is(clone.CheckRedirect(nil, nil), redirect) || rt.TLSClientConfig.RootCAs != base.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs {
		t.Fatal("HTTP client or TLS policy changed")
	}
	req, err := http.NewRequestWithContext(context.Background(), "GET", "https://api.telegram.org", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	via, err := rt.Proxy(req)
	if err != nil || via.Host != "proxy.example:3128" || via.Scheme != "https" || via.User.Username() != "user" {
		t.Fatal("invalid HTTP(S) proxy selection")
	}
	for _, bad := range []string{"socks5://example", "http://", "example:80", "https://example/path", "http://example:99999", "http://user:fixture@bad%zz", "http://example?x=1"} {
		got, err := telegram.NewHTTPClient(client, bad)
		if got != nil || err == nil || strings.Contains(err.Error(), "fixture") {
			t.Fatal("unsafe invalid proxy handling")
		}
	}
	wrapped := &http.Client{Transport: businessRuntimeTransport(func(*http.Request) (*http.Response, error) { panic("not executed") })}
	if got, err := telegram.NewHTTPClient(wrapped, ""); got != wrapped || err != nil {
		t.Fatal("custom policy dropped")
	}
	if got, err := telegram.NewHTTPClient(wrapped, "http://proxy.example"); got != nil || err == nil {
		t.Fatal("custom transport policy silently bypassed")
	}
}

func TestTelegramProxyCarriesIdentityPollingAndAvatar(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var identity, polling, photo, tunnels atomic.Int32
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := "true"
		switch path.Base(r.URL.Path) {
		case "getMe":
			identity.Add(1)
			reply = `{"id":7,"username":"fixture_bot","active_usernames":[],"is_bot":true}`
		case "setMyProfilePhoto":
			photo.Add(1)
		case "getUpdates":
			polling.Add(1)
			reply = "[]"
			defer cancel()
		case "setMyCommands":
		default:
			t.Errorf("unexpected Telegram method")
		}
		fmt.Fprintf(w, `{"ok":true,"result":%s}`, reply)
	}))
	defer api.Close()
	// The CONNECT proxy is the only route to this private TLS fixture. Its
	// certificate only validates with the trust policy on the injected client.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != "api.telegram.org:443" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		upstream, err := net.DialTimeout("tcp", api.Listener.Addr().String(), time.Second)
		if err != nil {
			t.Error(err)
			return
		}
		defer upstream.Close()
		client, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer client.Close()
		tunnels.Add(1)
		io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n")
		go func() { _, _ = io.Copy(upstream, client); upstream.Close() }()
		_, _ = io.Copy(client, upstream)
	}))
	defer proxy.Close()
	base := api.Client()
	transport := base.Transport.(*http.Transport).Clone()
	transport.TLSClientConfig.ServerName = api.Certificate().DNSNames[0]
	proxyAddr := strings.TrimPrefix(proxy.URL, "http://")
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != proxyAddr {
			return nil, errors.New("only the proxy is reachable")
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	base.Transport = transport
	manager := New(Config{ConfigToken: "7:test", HTTPClient: base, TelegramProxyURL: proxy.URL, Logger: zap.NewNop()})
	tg, err := manager.createTelegramChannel(t.Context(), domain.ChannelInstance{ID: "tg-config", Source: domain.ChannelSourceConfig})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.httpClient.CloseIdleConnections()
	if err = tg.SetBotPhoto(ctx, avatarPNG(t, 12)); err != nil {
		t.Fatal(err)
	}
	if err = tg.Start(ctx, nil); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if identity.Load() != 1 || polling.Load() < 1 || photo.Load() != 1 || tunnels.Load() < 1 {
		t.Fatalf("getMe=%d getUpdates=%d setMyProfilePhoto=%d CONNECT=%d", identity.Load(), polling.Load(), photo.Load(), tunnels.Load())
	}
}
