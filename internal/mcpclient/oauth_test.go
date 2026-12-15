package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type oauthTransport struct {
	exchanges atomic.Int32
}

func (f *oauthTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	var body string
	switch r.URL.Path {
	case "/.well-known/oauth-protected-resource/mcp":
		body = `{"resource":"https://fixture.example/mcp","authorization_servers":["https://auth.fixture.example"]}`
	case "/.well-known/oauth-authorization-server":
		body = `{"issuer":"https://auth.fixture.example","authorization_endpoint":"https://auth.fixture.example/authorize","token_endpoint":"https://auth.fixture.example/token","code_challenge_methods_supported":["S256"]}`
	case "/token":
		f.exchanges.Add(1)
		_ = r.ParseForm()
		if r.Form.Get("resource") != "https://fixture.example/mcp" || r.Form.Get("code_verifier") == "" && r.Form.Get("grant_type") == "authorization_code" {
			return nil, ErrDenied
		}
		body = `{"access_token":"OAUTH-CANARY","refresh_token":"REFRESH-CANARY","token_type":"Bearer","expires_in":3600,"scope":"read"}`
	default:
		return nil, ErrDenied
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
}
func oauthFixture(t *testing.T) (fixtureState, Connection, *oauthTransport) {
	t.Helper()
	f := fixture(t)
	c, _ := setup(t, f)
	s := f.s
	s.mu.Lock()
	s.deploymentOrigins = append(s.deploymentOrigins, "https://auth.fixture.example")
	s.policy.AllowedOrigins = append(s.policy.AllowedOrigins, "https://auth.fixture.example")
	s.mu.Unlock()
	transport := &oauthTransport{}
	s.protocol = &SDKProtocol{Transport: transport}
	c, _ = s.Connection(context.Background(), f.sc, c.ID)
	return f, c, transport
}
func TestOAuthPKCEStateOwnerAndReplay(t *testing.T) {
	f, c, transport := oauthFixture(t)
	target, e := f.s.BeginOAuth(context.Background(), f.sc, c.ID, OAuthStart{ClientID: "registered-client", Issuer: "https://auth.fixture.example", Scopes: "read", Revision: c.Revision}, "https://iulita.example/api/mcp/oauth/callback", "BROWSER-COOKIE")
	if e != nil {
		t.Fatal(e)
	}
	u, _ := url.Parse(target)
	q := u.Query()
	if q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" || q.Get("resource") != c.Endpoint {
		t.Fatal(q)
	}
	state := q.Get("state")
	if e = f.s.FinishOAuth(context.Background(), state, "code", "https://auth.fixture.example", "wrong-cookie"); !errors.Is(e, ErrDenied) {
		t.Fatal(e)
	}
	if e = f.s.FinishOAuth(context.Background(), state, "code", "https://other.example", "BROWSER-COOKIE"); !errors.Is(e, ErrDenied) {
		t.Fatal(e)
	}
	if e = f.s.FinishOAuth(context.Background(), state, "code", "https://auth.fixture.example", "BROWSER-COOKIE"); e != nil {
		t.Fatal(e)
	}
	if e = f.s.FinishOAuth(context.Background(), state, "code", "https://auth.fixture.example", "BROWSER-COOKIE"); e == nil || transport.exchanges.Load() != 1 {
		t.Fatal(e)
	}
	v, _ := f.s.Connection(context.Background(), f.sc, c.ID)
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), "OAUTH-CANARY") || v.Desired != "disabled" {
		t.Fatal(string(raw))
	}
}
func TestOAuthCallbackAfterDisableAndRefresh(t *testing.T) {
	f, c, transport := oauthFixture(t)
	target, e := f.s.BeginOAuth(context.Background(), f.sc, c.ID, OAuthStart{ClientID: "client", Issuer: "https://auth.fixture.example", Scopes: "read", Revision: c.Revision}, "https://iulita.example/api/mcp/oauth/callback", "cookie")
	if e != nil {
		t.Fatal(e)
	}
	u, _ := url.Parse(target)
	current, _ := f.s.Connection(context.Background(), f.sc, c.ID)
	_, _ = f.s.Action(context.Background(), f.sc, c.ID, "disconnect", current.Revision)
	if e = f.s.FinishOAuth(context.Background(), u.Query().Get("state"), "code", "https://auth.fixture.example", "cookie"); !errors.Is(e, ErrConflict) || transport.exchanges.Load() != 0 {
		t.Fatal(e)
	}
	f.s.mu.Lock()
	conn := f.s.connections[c.ID]
	conn.OAuth = &OAuthBinding{Issuer: "https://auth.fixture.example", ClientID: "client", Resource: conn.Endpoint, TokenEndpoint: "https://auth.fixture.example/token", RefreshToken: "REFRESH", Scopes: "read", Expiry: time.Now().Add(-time.Second)}
	conn.AuthMode = "oauth"
	conn.AuthState = "valid"
	conn.Desired = "disabled"
	f.s.mu.Unlock()
	if e = f.s.RefreshAuth(context.Background(), f.sc, c.ID); !errors.Is(e, ErrUnavailable) || transport.exchanges.Load() != 0 {
		t.Fatal("disabled connection refreshed credentials", e)
	}
	// Explicit connection actions may refresh credentials before discovery.
	if _, e = f.s.refreshAuth(context.Background(), f.sc, c.ID, 0, true); e != nil {
		t.Fatal(e)
	}
	v, _ := f.s.Connection(context.Background(), f.sc, c.ID)
	if v.Desired != "disabled" || v.AuthState != "valid" {
		t.Fatal(v)
	}
}

type authRoundTrip func(*http.Request) (*http.Response, error)

func (f authRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOAuthDiscoveryAndIssuerAdvertisement(t *testing.T) {
	for _, required := range []bool{false, true} {
		t.Run(fmt.Sprint(required), func(t *testing.T) {
			f, c, transport := oauthFixture(t)
			f.s.protocol = &SDKProtocol{Transport: authRoundTrip(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/mcp" {
					return &http.Response{StatusCode: 401, Header: http.Header{"Www-Authenticate": {`Bearer resource_metadata="https://fixture.example/custom-metadata", scope="read"`}}, Body: io.NopCloser(strings.NewReader(""))}, nil
				}
				if r.URL.Path == "/.well-known/oauth-authorization-server" {
					return nil, ErrUnavailable
				}
				if r.URL.Path == "/custom-metadata" {
					clone := r.Clone(r.Context())
					clone.URL.Path = "/.well-known/oauth-protected-resource/mcp"
					return transport.RoundTrip(clone)
				}
				if r.URL.Path == "/.well-known/openid-configuration" {
					body := fmt.Sprintf(`{"issuer":"https://auth.fixture.example","authorization_endpoint":"https://auth.fixture.example/authorize","token_endpoint":"https://auth.fixture.example/token","code_challenge_methods_supported":["S256"],"authorization_response_iss_parameter_supported":%t}`, required)
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
				}
				return transport.RoundTrip(r)
			})}
			target, e := f.s.BeginOAuth(context.Background(), f.sc, c.ID, OAuthStart{ClientID: "client", Issuer: "https://auth.fixture.example", Revision: c.Revision}, "https://iulita.example/api/mcp/oauth/callback", "cookie")
			if e != nil {
				t.Fatal(e)
			}
			u, _ := url.Parse(target)
			if u.Query().Get("scope") != "read" {
				t.Fatal("lost challenge scopes")
			}
			e = f.s.FinishOAuth(context.Background(), u.Query().Get("state"), "code", "", "cookie")
			if required {
				if !errors.Is(e, ErrDenied) || transport.exchanges.Load() != 0 {
					t.Fatal(e)
				}
			} else if e != nil {
				t.Fatal(e)
			}
		})
	}
}

func TestOAuthWorkIsCancelledAndDrainedOnShutdown(t *testing.T) {
	f, c, _ := oauthFixture(t)
	entered := make(chan struct{})
	var once sync.Once
	f.s.protocol = &SDKProtocol{Transport: authRoundTrip(func(r *http.Request) (*http.Response, error) {
		once.Do(func() { close(entered) })
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	done := make(chan error, 1)
	go func() {
		_, e := f.s.BeginOAuth(context.Background(), f.sc, c.ID, OAuthStart{ClientID: "client", Issuer: "https://auth.fixture.example", Revision: c.Revision}, "https://iulita.example/callback", "cookie")
		done <- e
	}()
	<-entered
	if e := f.s.Close(); e != nil {
		t.Fatal(e)
	}
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("authorization survived shutdown")
		}
	case <-time.After(time.Second):
		t.Fatal("OAuth did not return after shutdown")
	}
}

func TestDisconnectCancelsPendingOAuthRefresh(t *testing.T) {
	f, c, _ := oauthFixture(t)
	f.s.mu.Lock()
	conn := f.s.connections[c.ID]
	conn.OAuth = &OAuthBinding{Issuer: "https://auth.fixture.example", ClientID: "client", Resource: c.Endpoint, TokenEndpoint: "https://auth.fixture.example/token", RefreshToken: "fixture", Expiry: time.Now().Add(-time.Second)}
	conn.AuthMode = "oauth"
	conn.AuthState = "valid"
	f.s.mu.Unlock()
	entered := make(chan struct{})
	f.s.protocol = &SDKProtocol{Transport: authRoundTrip(func(r *http.Request) (*http.Response, error) {
		close(entered)
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	done := make(chan error, 1)
	go func() { done <- f.s.RefreshAuth(context.Background(), f.sc, c.ID) }()
	<-entered
	current, _ := f.s.Connection(context.Background(), f.sc, c.ID)
	if _, e := f.s.Action(context.Background(), f.sc, c.ID, "disconnect", current.Revision); e != nil {
		t.Fatal(e)
	}
	select {
	case e := <-done:
		if !errors.Is(e, ErrConflict) {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("disconnect did not cancel refresh")
	}
}

func TestMCPRefreshPersistsPendingBeforeTokenDispatchAndBlocksRestart(t *testing.T) {
	fixture, connection, _ := oauthFixture(t)
	fixture.s.mu.Lock()
	stored := fixture.s.connections[connection.ID]
	stored.OAuth = &OAuthBinding{Issuer: "https://auth.fixture.example", ClientID: "client", Resource: connection.Endpoint, TokenEndpoint: "https://auth.fixture.example/token", RefreshToken: "synthetic-refresh", Expiry: time.Now().Add(-time.Hour)}
	stored.AuthMode = "oauth"
	stored.AuthState = "valid"
	fixture.s.mu.Unlock()
	sends := 0
	fixture.s.protocol = &SDKProtocol{Transport: authRoundTrip(func(*http.Request) (*http.Response, error) {
		sends++
		record, err := fixture.repo.GetMCPRecord(context.Background(), fixture.sc.OwnerID, connection.ID, "connection")
		if err != nil {
			t.Fatal(err)
		}
		plain, err := fixture.vault.OpenPrivate(record.Payload)
		if err != nil {
			t.Fatal(err)
		}
		var persisted storedConnection
		if err = json.Unmarshal([]byte(plain), &persisted); err != nil {
			t.Fatal(err)
		}
		if persisted.AuthState != "refresh_pending" {
			t.Fatalf("rotating token dispatched without durable pending fence: %s", persisted.AuthState)
		}
		return nil, io.ErrUnexpectedEOF
	})}
	if err := fixture.s.RefreshAuth(context.Background(), fixture.sc, connection.ID); err == nil {
		t.Fatal("lost response became success")
	}
	// Emulate reloaded pending state at the crash point: retry must fail before HTTP.
	fixture.s.mu.Lock()
	fixture.s.connections[connection.ID].AuthState = "refresh_pending"
	fixture.s.refreshing = map[string]chan struct{}{}
	fixture.s.mu.Unlock()
	if err := fixture.s.RefreshAuth(context.Background(), fixture.sc, connection.ID); err == nil || sends != 1 {
		t.Fatalf("pending refresh replayed sends=%d err=%v", sends, err)
	}
}

// Simulate deployment restrictions changing without a dashboard policy edit.
// The saved policy epoch therefore remains the same.
func setOAuthTestOrigins(s *Service, origins ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deploymentOrigins = origins
	s.policy.AllowedOrigins = origins
}

func beginPublicOAuth(t *testing.T, f fixtureState, c Connection) func() error {
	t.Helper()
	setOAuthTestOrigins(f.s, "*")
	const issuer = "https://auth.fixture.example"
	target, err := f.s.BeginOAuth(context.Background(), f.sc, c.ID, OAuthStart{
		ClientID: "public-client", Issuer: issuer, Scopes: "read", Revision: c.Revision,
	}, "https://iulita.example/api/mcp/oauth/callback", "cookie")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(target)
	if err != nil || safeOrigin(target) != issuer || u.Query().Get("resource") != c.Endpoint || u.Query().Get("state") == "" {
		t.Fatal("invalid cross-origin authorization URL")
	}
	return func() error {
		return f.s.FinishOAuth(context.Background(), u.Query().Get("state"), "code", issuer, "cookie")
	}
}

func TestOAuthSetupOnlyOnOwnerDashboardDetail(t *testing.T) {
	f, c, _ := oauthFixture(t)
	ctx := t.Context()
	finish := beginPublicOAuth(t, f, c)
	if pending, err := f.s.DashboardConnection(ctx, f.sc, c.ID); err != nil || pending.OAuthSetup != nil {
		t.Fatal("pending OAuth flow exposed as a saved binding", err)
	}
	if err := finish(); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []Scope{
		{OwnerID: "other", CallerID: "dashboard", Private: true},
		{OwnerID: f.sc.OwnerID, CallerID: "dashboard"},
		{OwnerID: f.sc.OwnerID, CallerID: "main", Private: true},
		{OwnerID: f.sc.OwnerID, CallerID: "native", Private: true},
	} {
		if got, err := f.s.DashboardConnection(ctx, scope, c.ID); !errors.Is(err, ErrDenied) || got.OAuthSetup != nil {
			t.Fatal("non-owner or non-dashboard access to OAuth settings", err)
		}
	}
	detail, err := f.s.DashboardConnection(ctx, f.sc, c.ID)
	if err != nil || detail.ID != c.ID || detail.Endpoint != c.Endpoint || !detail.CatalogIncluded {
		t.Fatal("owner detail lost connection fields", err)
	}
	raw, err := json.Marshal(detail)
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		Setup map[string]string `json:"oauth_setup"`
	}
	if decodeErr := json.Unmarshal(raw, &response); decodeErr != nil || len(response.Setup) != 3 ||
		response.Setup["issuer"] != "https://auth.fixture.example" || response.Setup["client_id"] != "public-client" ||
		response.Setup["scopes"] != "read" {
		t.Fatal("sign-in form must only contain the three public settings", decodeErr)
	}
	for _, private := range []string{"OAUTH-CANARY", "REFRESH-CANARY", "/token", "cookie_hash", "verifier"} {
		if strings.Contains(string(raw), private) {
			t.Fatal("OAuth detail exposed private authentication material")
		}
	}
	for _, caller := range []string{"dashboard", "main", "native"} {
		sc := f.sc
		sc.CallerID = caller
		snapshot, snapErr := f.s.Snapshot(ctx, sc)
		ordinary, readErr := f.s.Connection(ctx, sc, c.ID)
		body, encodeErr := json.Marshal([]any{snapshot, ordinary})
		if snapErr != nil || readErr != nil || encodeErr != nil || strings.Contains(string(body), "oauth_setup") ||
			strings.Contains(string(body), "public-client") || strings.Contains(string(body), "auth.fixture.example") {
			t.Fatalf("OAuth setup escaped dashboard detail for %s", caller)
		}
	}
}

func TestOAuthSetupRequiresCurrentBinding(t *testing.T) {
	f, c, _ := oauthFixture(t)
	ctx := t.Context()
	if err := beginPublicOAuth(t, f, c)(); err != nil {
		t.Fatal(err)
	}
	for _, origin := range []string{"https://fixture.example", "https://auth.fixture.example"} {
		setOAuthTestOrigins(f.s, origin)
		if detail, err := f.s.DashboardConnection(ctx, f.sc, c.ID); err != nil || detail.OAuthSetup != nil {
			t.Fatal("setup offered with a disallowed OAuth origin", err)
		}
	}
	setOAuthTestOrigins(f.s, "*")
	detail, err := f.s.DashboardConnection(ctx, f.sc, c.ID)
	if err != nil || detail.OAuthSetup == nil {
		t.Fatal("valid binding missing", err)
	}
	if _, updateErr := f.s.Update(ctx, f.sc, c.ID, detail.Revision, Draft{
		Label: c.Label, Domain: c.Domain, Transport: "http", Endpoint: "https://fixture.example/other", ResultMode: "private",
	}); updateErr != nil {
		t.Fatal(updateErr)
	}
	if changed, readErr := f.s.DashboardConnection(ctx, f.sc, c.ID); readErr != nil || changed.OAuthSetup != nil {
		t.Fatal("setup crossed resource boundary", readErr)
	}
}

func TestOAuthPublicOriginsAndNarrowedPolicy(t *testing.T) {
	f, c, transport := oauthFixture(t)
	finish := beginPublicOAuth(t, f, c)
	for _, keep := range []string{"https://auth.fixture.example", "https://fixture.example"} {
		setOAuthTestOrigins(f.s, keep)
		if err := finish(); !errors.Is(err, ErrDenied) || transport.exchanges.Load() != 0 {
			t.Fatalf("code exchange admitted with only %s allowed: %v", keep, err)
		}
	}
	// A policy rejection before dispatch does not consume the browser state.
	setOAuthTestOrigins(f.s, "*")
	if err := finish(); err != nil || transport.exchanges.Load() != 1 {
		t.Fatalf("public cross-origin OAuth failed: %v", err)
	}
	f.s.mu.Lock()
	conn := f.s.connections[c.ID]
	conn.OAuth.Expiry = time.Now().Add(-time.Minute)
	revision := conn.Revision
	f.s.mu.Unlock()
	for _, keep := range []string{"https://auth.fixture.example", "https://fixture.example"} {
		setOAuthTestOrigins(f.s, keep)
		_, err := f.s.Action(context.Background(), f.sc, c.ID, "connect", revision)
		if !errors.Is(err, ErrDenied) || transport.exchanges.Load() != 1 {
			t.Fatalf("refresh admitted with only %s allowed: %v", keep, err)
		}
	}
	after, err := f.s.Connection(context.Background(), f.sc, c.ID)
	if err != nil || after.Revision != revision || after.AuthState != "valid" || after.Desired != "disabled" {
		t.Fatalf("denied refresh mutated the connection: %v", err)
	}
}

func TestOAuthNarrowedWhileTokenResponsePending(t *testing.T) {
	for _, grant := range []string{"authorization_code", "refresh_token"} {
		t.Run(grant, func(t *testing.T) {
			f, c, transport := oauthFixture(t)
			run := beginPublicOAuth(t, f, c)
			if grant == "refresh_token" {
				if err := run(); err != nil {
					t.Fatal(err)
				}
				f.s.mu.Lock()
				f.s.connections[c.ID].OAuth.Expiry = time.Now().Add(-time.Minute)
				f.s.mu.Unlock()
				run = func() error {
					_, err := f.s.refreshAuth(context.Background(), f.sc, c.ID, 0, true)
					return err
				}
			}
			entered := make(chan struct{})
			release := make(chan struct{})
			f.s.protocol = &SDKProtocol{Transport: authRoundTrip(func(r *http.Request) (*http.Response, error) {
				close(entered)
				select {
				case <-release:
					return transport.RoundTrip(r)
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
			})}
			done := make(chan error, 1)
			go func() { done <- run() }()
			select {
			case <-entered:
			case err := <-done:
				t.Fatalf("token request did not start: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("timeout waiting for token request")
			}
			before, err := f.s.Connection(context.Background(), f.sc, c.ID)
			setOAuthTestOrigins(f.s, "https://auth.fixture.example")
			close(release)
			if err != nil {
				t.Fatal(err)
			}
			if err = <-done; !errors.Is(err, ErrConflict) {
				t.Fatalf("accepted stale token response: %v", err)
			}
			after, err := f.s.Connection(context.Background(), f.sc, c.ID)
			if err != nil || after.Revision != before.Revision || after.AuthState != before.AuthState || after.Generation != before.Generation {
				t.Fatalf("stale token response altered credentials: %v", err)
			}
		})
	}
}
