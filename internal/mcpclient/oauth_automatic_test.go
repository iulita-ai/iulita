package mcpclient

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

const automaticRedirect = "https://iulita.example/api/mcp/oauth/callback"

func oauthJSON(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestOAuthAutomaticMetadataClient(t *testing.T) {
	const (
		issuer   = "https://mail.example"
		resource = issuer + "/mcp"
		scope    = "https://mail.example/dev/mcp"
	)
	ctx := t.Context()
	f := fixture(t)
	setOAuthTestOrigins(f.s, issuer)
	c, err := f.s.Create(ctx, f.sc, Draft{Label: "Mail", Endpoint: resource, Domain: "personal", ResultMode: "private"})
	if err != nil {
		t.Fatal(err)
	}
	clientID, err := OAuthClientID(automaticRedirect)
	if err != nil {
		t.Fatal(err)
	}
	var challenge string
	exchanges := 0
	f.s.protocol = &SDKProtocol{Transport: authRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("authorization probe disclosed credentials")
		}
		switch r.Method + " " + r.URL.String() {
		case "POST " + resource, "GET " + resource:
			resp := oauthJSON(`{}`)
			resp.StatusCode = http.StatusUnauthorized
			resp.Header.Set("WWW-Authenticate", `Bearer resource_metadata="https://mail.example/.well-known/oauth-protected-resource", scope="`+scope+`"`)
			return resp, nil
		case "GET " + issuer + "/.well-known/oauth-protected-resource":
			return oauthJSON(`{"resource":"` + resource + `","authorization_servers":["` + issuer + `"],"scopes_supported":["` + scope + `","other"]}`), nil
		case "GET " + issuer + "/.well-known/oauth-authorization-server":
			return oauthJSON(`{"issuer":"https://mail.example","authorization_endpoint":"https://mail.example/oauth/authorize","token_endpoint":"https://mail.example/oauth/refresh","code_challenge_methods_supported":["S256"],"client_id_metadata_document_supported":true}`), nil
		case "POST " + issuer + "/oauth/refresh":
			exchanges++
			if parseErr := r.ParseForm(); parseErr != nil || r.Form.Get("grant_type") != "authorization_code" ||
				r.Form.Get("code") != "code" || r.Form.Get("resource") != resource ||
				r.Form.Get("client_id") != clientID || r.Form.Get("redirect_uri") != automaticRedirect ||
				r.Form.Has("client_secret") || digest(r.Form.Get("code_verifier")) != challenge {
				t.Error("invalid public client token exchange or PKCE verifier")
				return nil, ErrInvalid
			}
			return oauthJSON(`{"access_token":"synthetic","refresh_token":"synthetic-refresh","token_type":"Bearer","expires_in":3600,"scope":"` + scope + `"}`), nil
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			return nil, ErrDenied
		}
	})}
	c, err = f.s.Action(ctx, f.sc, c.ID, "connect", c.Revision)
	if err != nil || c.ErrorCode != "auth_required" || c.CheckedAt.IsZero() {
		t.Fatal("expected a failed catalog check before authorization", err)
	}
	target, err := f.s.BeginOAuth(ctx, f.sc, c.ID, OAuthStart{Automatic: true, Revision: c.Revision}, automaticRedirect, "cookie")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(target)
	if err != nil || safeOrigin(target) != issuer || u.Path != "/oauth/authorize" {
		t.Fatal("invalid automatic authorization target", err)
	}
	q := u.Query()
	challenge = q.Get("code_challenge")
	if q.Get("client_id") != clientID || q.Get("redirect_uri") != automaticRedirect ||
		q.Get("scope") != scope || q.Get("resource") != resource || q.Get("response_type") != "code" ||
		q.Get("state") == "" || q.Get("code_challenge_method") != "S256" || challenge == "" {
		t.Fatal("automatic flow lost the client binding, challenge scope or PKCE")
	}
	finish := func(cookie string) (string, error) {
		return f.s.FinishOAuthConnection(ctx, q.Get("state"), "code", "", cookie)
	}
	if id, finishErr := f.s.FinishOAuthAt(ctx, q.Get("state"), "code", "", "cookie", FastmailCallbackPath); !errors.Is(finishErr, ErrDenied) || id != "" || exchanges != 0 {
		t.Fatal("a generic flow was accepted on the Fastmail callback", finishErr)
	}
	if id, finishErr := finish("other"); !errors.Is(finishErr, ErrDenied) || id != "" || exchanges != 0 {
		t.Fatal("unbound callback disclosed a connection or exchanged the code", finishErr)
	}
	if id, finishErr := finish("cookie"); finishErr != nil || id != c.ID || exchanges != 1 {
		t.Fatal("callback failed to return the authorized connection", finishErr)
	}
	if id, finishErr := finish("cookie"); !errors.Is(finishErr, ErrDenied) || id != "" || exchanges != 1 {
		t.Fatal("replayed callback returned the connection or exchanged the code", finishErr)
	}
	detail, err := f.s.DashboardConnection(ctx, f.sc, c.ID)
	if err != nil || detail.AuthState != "valid" || detail.Health != "stopped" || detail.Desired != "disabled" ||
		detail.ErrorCode != "" || !detail.CheckedAt.IsZero() || detail.OAuthSetup == nil ||
		detail.OAuthSetup.Issuer != issuer || detail.OAuthSetup.ClientID != clientID || detail.OAuthSetup.Scopes != scope {
		t.Fatal("authorized connection retained obsolete health or lost its public binding", err)
	}
}

func TestOAuthAutomaticSelection(t *testing.T) {
	const issuer = "https://auth.fixture.example"
	const servers = `["https://auth.fixture.example"]`
	const supported = `,"client_id_metadata_document_supported":true`
	for _, tt := range []struct {
		name, servers, capability, explicitScopes string
		wantErr                                   error
	}{
		{"missing issuer", `[]`, supported, "", ErrOAuthManualRequired},
		{"ambiguous issuer", `["https://auth.fixture.example","https://other.example"]`, supported, "", ErrOAuthManualRequired},
		{"insecure issuer", `["http://auth.fixture.example"]`, supported, "", ErrOAuthManualRequired},
		{"issuer query", `["https://auth.fixture.example?x=y"]`, supported, "", ErrOAuthManualRequired},
		{"blocked issuer", `["https://other.example"]`, supported, "", ErrOriginDenied},
		{"unsupported", servers, "", "", ErrOAuthManualRequired},
		{"registration only", servers, `,"registration_endpoint":"https://auth.fixture.example/register"`, "", ErrOAuthManualRequired},
		{"disabled", servers, `,"client_id_metadata_document_supported":false`, "", ErrOAuthManualRequired},
		{"invalid support flag", servers, `,"client_id_metadata_document_supported":"true"`, "", ErrOAuthManualRequired},
		{"no challenge scope", servers, supported, "", nil},
		{"explicit scope", servers, supported, "read", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, c, _ := oauthFixture(t)
			f.s.protocol = &SDKProtocol{Transport: authRoundTrip(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet {
					t.Fatal("automatic discovery attempted a write")
				}
				switch r.URL.String() {
				case c.Endpoint:
					resp := oauthJSON(`{}`)
					resp.StatusCode = http.StatusMethodNotAllowed
					return resp, nil
				case "https://fixture.example/.well-known/oauth-protected-resource/mcp":
					return oauthJSON(fmt.Sprintf(`{"resource":%q,"authorization_servers":%s,"scopes_supported":["read","write"]}`, c.Endpoint, tt.servers)), nil
				case issuer + "/.well-known/oauth-authorization-server":
					return oauthJSON(`{"issuer":"https://auth.fixture.example","authorization_endpoint":"https://auth.fixture.example/authorize?scope=write","token_endpoint":"https://auth.fixture.example/token","code_challenge_methods_supported":["S256"]` + tt.capability + `}`), nil
				default:
					t.Fatal("unexpected automatic discovery destination", r.URL)
					return nil, ErrDenied
				}
			})}
			target, err := f.s.BeginOAuth(t.Context(), f.sc, c.ID, OAuthStart{Automatic: true, Revision: c.Revision, Scopes: tt.explicitScopes}, automaticRedirect, "cookie")
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("got %v, want %v", err, tt.wantErr)
			}
			if err != nil {
				if target != "" || len(f.s.oauthExpiry) != 0 {
					t.Fatal("failed automatic discovery created a browser flow")
				}
				return
			}
			u, err := url.Parse(target)
			if err != nil || u.Query().Get("scope") != tt.explicitScopes || u.Query().Has("scope") != (tt.explicitScopes != "") {
				t.Fatal("automatic discovery requested unselected scopes")
			}
		})
	}
}

func TestOAuthAutomaticRejectsAmbiguousAndMismatchedMetadata(t *testing.T) {
	for _, tt := range []struct {
		name             string
		challenges       []string
		resource, issuer string
		wantErr          error
	}{
		{"two bearer challenges", []string{`Bearer scope="read"`, `Bearer scope="write"`}, "", "", ErrOAuthManualRequired},
		{"other resource", nil, "https://fixture.example/other", "", ErrDenied},
		{"other issuer", nil, "https://fixture.example/mcp", "https://other.example", ErrDenied},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, c, _ := oauthFixture(t)
			f.s.protocol = &SDKProtocol{Transport: authRoundTrip(func(r *http.Request) (*http.Response, error) {
				switch r.URL.String() {
				case c.Endpoint:
					resp := oauthJSON(`{}`)
					resp.StatusCode = http.StatusUnauthorized
					resp.Header["Www-Authenticate"] = tt.challenges
					return resp, nil
				case "https://fixture.example/.well-known/oauth-protected-resource/mcp":
					return oauthJSON(fmt.Sprintf(`{"resource":%q,"authorization_servers":["https://auth.fixture.example"]}`, tt.resource)), nil
				case "https://auth.fixture.example/.well-known/oauth-authorization-server":
					return oauthJSON(fmt.Sprintf(`{"issuer":%q,"client_id_metadata_document_supported":true,"authorization_endpoint":"https://auth.fixture.example/authorize","token_endpoint":"https://auth.fixture.example/token","code_challenge_methods_supported":["S256"]}`, tt.issuer)), nil
				default:
					t.Fatal("unexpected automatic discovery destination", r.URL)
					return nil, ErrDenied
				}
			})}
			target, err := f.s.BeginOAuth(t.Context(), f.sc, c.ID, OAuthStart{Automatic: true, Revision: c.Revision}, automaticRedirect, "cookie")
			if !errors.Is(err, tt.wantErr) || target != "" || len(f.s.oauthExpiry) != 0 {
				t.Fatalf("got %v, want %v and no pending flow", err, tt.wantErr)
			}
		})
	}
}
