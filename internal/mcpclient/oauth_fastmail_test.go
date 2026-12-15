package mcpclient

import (
	"errors"
	"net/http"
	"net/url"
	"testing"
)

func TestFastmailRedirectUsesTrustedConfiguration(t *testing.T) {
	for _, base := range []string{"https://iulita.example", "https://iulita.example:443/dashboard"} {
		got, err := FastmailRedirect(base + "/api/mcp/oauth/callback")
		if err != nil || got != base+"/api/mcp/oauth/fastmail/callback" {
			t.Fatalf("unexpected Fastmail redirect %q %v", got, err)
		}
	}
	for _, redirect := range []string{
		"http://iulita.example/api/mcp/oauth/callback", "https://localhost/api/mcp/oauth/callback",
		"https://iulita.example/callback", "https://iulita.example/../api/mcp/oauth/callback",
		"https://iulita.example/api/mcp/oauth/fastmail/callback", automaticRedirect + "?next=evil", automaticRedirect + "#",
	} {
		if got, err := FastmailRedirect(redirect); !errors.Is(err, ErrInvalid) || got != "" {
			t.Errorf("unsafe callback accepted %q", redirect)
		}
	}
}

func fastmailOAuthFixture(t *testing.T, transport authRoundTrip) (fixtureState, Connection) {
	t.Helper()
	f := fixture(t)
	setOAuthTestOrigins(f.s, "*")
	f.s.protocol = &SDKProtocol{Transport: transport}
	c, err := f.s.Create(t.Context(), f.sc, Draft{Label: "Mail", Endpoint: "https://api.fastmail.com/mcp", Domain: "personal", ResultMode: "private"})
	if err != nil {
		t.Fatal(err)
	}
	return f, c
}

func TestFastmailOAuthRequiresRegistrationBeforeDiscovery(t *testing.T) {
	f, c := fastmailOAuthFixture(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("sent an HTTP request before checking the Fastmail registration")
		return nil, ErrDenied
	})
	for _, tc := range []struct {
		in       OAuthStart
		redirect string
		wantErr  error
	}{
		{OAuthStart{Automatic: true}, automaticRedirect, ErrOAuthManualRequired},
		{OAuthStart{Issuer: fastmailIssuer, ClientID: "https://iulita.example/api/mcp/oauth/client.json"}, automaticRedirect, ErrOAuthManualRequired},
		{OAuthStart{Issuer: fastmailIssuer, ClientID: " "}, automaticRedirect, ErrOAuthManualRequired},
		{OAuthStart{Issuer: "https://other.example", ClientID: "registered"}, automaticRedirect, ErrOAuthManualRequired},
		{OAuthStart{Issuer: fastmailIssuer, ClientID: "registered"}, "https://iulita.example/wrong", ErrInvalid},
	} {
		tc.in.Revision = c.Revision
		target, err := f.s.BeginOAuth(t.Context(), f.sc, c.ID, tc.in, tc.redirect, "cookie")
		if !errors.Is(err, tc.wantErr) || target != "" || len(f.s.oauthExpiry) != 0 {
			t.Fatalf("unexpected authorization flow or error %v, want %v", err, tc.wantErr)
		}
	}
}

func TestFastmailOAuthRegisteredClient(t *testing.T) {
	const (
		client    = "registered-fastmail-client"
		scope     = "https://www.fastmail.com/dev/mcp"
		redirect  = "https://iulita.example/base/api/mcp/oauth/callback"
		dedicated = "https://iulita.example/base/api/mcp/oauth/fastmail/callback"
	)
	ctx := t.Context()
	var challenge string
	exchanges := 0
	f, c := fastmailOAuthFixture(t, func(r *http.Request) (*http.Response, error) {
		switch r.Method + " " + r.URL.String() {
		case "GET https://api.fastmail.com/mcp":
			resp := oauthJSON(`{}`)
			resp.StatusCode = http.StatusUnauthorized
			resp.Header.Set("WWW-Authenticate", `Bearer resource_metadata="https://api.fastmail.com/.well-known/oauth-protected-resource", scope="`+scope+`"`)
			return resp, nil
		case "GET https://api.fastmail.com/.well-known/oauth-protected-resource":
			return oauthJSON(`{"resource":"https://api.fastmail.com/mcp","authorization_servers":["https://api.fastmail.com"]}`), nil
		case "GET https://api.fastmail.com/.well-known/oauth-authorization-server":
			return oauthJSON(`{"issuer":"https://api.fastmail.com","authorization_endpoint":"https://api.fastmail.com/oauth/authorize","token_endpoint":"https://api.fastmail.com/oauth/refresh","code_challenge_methods_supported":["S256"],"client_id_metadata_document_supported":true}`), nil
		case "POST https://api.fastmail.com/oauth/refresh":
			exchanges++
			if r.ParseForm() != nil || r.PostForm.Get("grant_type") != "authorization_code" || r.PostForm.Get("code") != "code" ||
				r.PostForm.Get("client_id") != client || r.PostForm.Get("redirect_uri") != dedicated ||
				r.PostForm.Get("resource") != FastmailEndpoint || digest(r.PostForm.Get("code_verifier")) != challenge {
				t.Fatal("token exchange lost the registered client, dedicated redirect or PKCE")
			}
			return oauthJSON(`{"access_token":"synthetic","refresh_token":"synthetic-refresh","token_type":"bearer","expires_in":3600,"scope":"` + scope + `"}`), nil
		default:
			t.Fatal("unexpected Fastmail request", r.Method, r.URL.Path)
			return nil, ErrDenied
		}
	})
	target, err := f.s.BeginOAuth(ctx, f.sc, c.ID, OAuthStart{
		Issuer: "https://api.fastmail.com", ClientID: client, Revision: c.Revision,
	}, redirect, "cookie")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(target)
	if err != nil || safeOrigin(target) != fastmailIssuer || u.Path != "/oauth/authorize" {
		t.Fatal("invalid Fastmail authorization destination", err)
	}
	q := u.Query()
	challenge = q.Get("code_challenge")
	state := q.Get("state")
	if state == "" || q.Get("client_id") != client || q.Get("redirect_uri") != dedicated || q.Get("scope") != scope ||
		q.Get("resource") != FastmailEndpoint || q.Get("code_challenge_method") != "S256" || challenge == "" {
		t.Fatal("authorization request lost the dedicated callback, registration, scope or PKCE")
	}
	for _, path := range []string{"", oauthCallbackPath, FastmailCallbackPath + "/", "/other" + FastmailCallbackPath} {
		if id, callbackErr := f.s.FinishOAuthAt(ctx, state, "code", "", "cookie", path); !errors.Is(callbackErr, ErrDenied) || id != "" || exchanges != 0 {
			t.Fatal("Fastmail callback accepted on a different route", path, callbackErr)
		}
	}
	if callbackErr := f.s.FinishOAuth(ctx, state, "code", "", "cookie"); !errors.Is(callbackErr, ErrDenied) || exchanges != 0 {
		t.Fatal("shared callback accepted Fastmail state", callbackErr)
	}
	finish := func(issuer string) (string, error) {
		return f.s.FinishOAuthAt(ctx, state, "code", issuer, "cookie", FastmailCallbackPath)
	}
	if id, callbackErr := finish("https://other.example"); !errors.Is(callbackErr, ErrDenied) || id != "" || exchanges != 0 {
		t.Fatal("incorrect issuer accepted on dedicated callback", callbackErr)
	}
	if id, callbackErr := finish(""); callbackErr != nil || id != c.ID || exchanges != 1 {
		t.Fatal("registered Fastmail callback failed", callbackErr)
	}
	if id, callbackErr := finish(""); !errors.Is(callbackErr, ErrDenied) || id != "" || exchanges != 1 {
		t.Fatal("Fastmail callback replayed", callbackErr)
	}
}

func TestFastmailOAuthRejectsLegacySharedCallback(t *testing.T) {
	old := OAuthFlow{Redirect: automaticRedirect, Binding: OAuthBinding{
		Resource: FastmailEndpoint, Issuer: fastmailIssuer, ClientID: "registered",
	}}
	if old.acceptsCallback(oauthCallbackPath) || old.acceptsCallback(FastmailCallbackPath) {
		t.Fatal("an outstanding Fastmail flow with the old shared redirect was accepted")
	}
}
