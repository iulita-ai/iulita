package dashboard

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/iulita-ai/iulita/internal/auth"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/credential"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/mcpclient"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
	"go.uber.org/zap"
)

const testMCPCallback = "https://assistant.example/api/mcp/oauth/callback"

type dashboardOAuthTransport struct{ supportsMetadata bool }

func (p *dashboardOAuthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "mail.example" || req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
		return nil, mcpclient.ErrDenied
	}
	var body string
	switch req.URL.Path {
	case "/.well-known/oauth-protected-resource/mcp":
		body = `{"resource":"https://mail.example/mcp","authorization_servers":["https://mail.example"]}`
	case "/.well-known/oauth-authorization-server":
		body = fmt.Sprintf(`{"issuer":"https://mail.example","authorization_endpoint":"https://mail.example/auth","token_endpoint":"https://mail.example/token","code_challenge_methods_supported":["S256"],"client_id_metadata_document_supported":%t}`, p.supportsMetadata)
	case "/token":
		if req.Method != "POST" || req.ParseForm() != nil || req.PostForm.Get("client_id") != "https://assistant.example"+mcpclient.OAuthClientPath || req.PostForm.Get("code_verifier") == "" {
			return nil, mcpclient.ErrDenied
		}
		body = `{"access_token":"fixture-access","token_type":"Bearer","expires_in":3600}`
	default:
		return nil, mcpclient.ErrDenied
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestMCPDashboardOAuthRoutes(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := sqlite.New(filepath.Join(t.TempDir(), "mcp.sqlite"))
	must(err)
	defer db.Close()
	must(db.RunMigrations(ctx))
	crypt, err := config.NewEncryptor(make([]byte, 32))
	must(err)
	provider := &dashboardOAuthTransport{}
	svc, err := mcpclient.New(mcpclient.Options{Repository: db, Vault: credential.NewStore(credential.NewStorageAdapter(db), crypt, zap.NewNop()), Protocol: &mcpclient.SDKProtocol{Transport: provider}, LockPath: filepath.Join(t.TempDir(), "mcp.lock"), Enabled: true, AllowedOrigins: []string{"*"}})
	must(err)
	defer svc.Close()
	scope := mcpclient.Scope{OwnerID: "owner", CallerID: "dashboard", Private: true}
	c, err := svc.Create(ctx, scope, mcpclient.Draft{Label: "Mail", Endpoint: "https://mail.example/mcp", Domain: "personal"})
	must(err)
	server := New(Config{Store: db, AuthService: auth.NewService(db, testJWTSecret, time.Hour, time.Hour), MCP: svc, MCPOAuthRedirect: testMCPCallback, Logger: zap.NewNop()})
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, auth.Claims{UserID: scope.OwnerID, Role: domain.RoleRegular, RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}}).SignedString([]byte(testJWTSecret))
	must(err)
	request := func(path, body string, authenticated bool, cookie *http.Cookie, status int) (http.Header, []byte) {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "untrusted.example"
		req.Header.Set("X-Forwarded-Host", "untrusted.example")
		req.Header.Set("Content-Type", "application/json")
		if authenticated {
			req.Header.Set("Authorization", "Bearer "+signed)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res, e := server.app.Test(req, 5000)
		must(e)
		defer res.Body.Close()
		data, e := io.ReadAll(res.Body)
		must(e)
		if res.StatusCode != status {
			t.Fatalf("%s wanted %d got %d", method, status, res.StatusCode)
		}
		return res.Header, data
	}
	const id = "https://assistant.example/api/mcp/oauth/client.json"
	hdr, body := request(mcpclient.OAuthClientPath+"?redirect_uri=untrusted.example", "", false, nil, 200)
	var doc struct {
		ClientID  string   `json:"client_id"`
		Name      string   `json:"client_name"`
		Redirects []string `json:"redirect_uris"`
		Method    string   `json:"token_endpoint_auth_method"`
	}
	must(json.Unmarshal(body, &doc))
	if doc.ClientID != id || doc.Name == "" || doc.Method != "none" || len(doc.Redirects) != 1 || doc.Redirects[0] != testMCPCallback ||
		strings.Contains(string(body), "untrusted") || strings.Contains(string(body), "client_secret") || hdr.Get("Set-Cookie") != "" || !strings.HasPrefix(hdr.Get("Content-Type"), "application/json") {
		t.Fatal("metadata must be public, match the deployment and contain no secrets")
	}
	path := "/api/mcp/connections/" + c.ID + "/oauth"
	input := fmt.Sprintf(`{"automatic":true,"revision":%d}`, c.Revision)
	request(path, input, false, nil, 401)
	h, _ := request(path, input, true, nil, 422)
	if h.Get("Set-Cookie") != "" {
		t.Fatal("failed discovery replaced an in-progress cookie")
	}
	provider.supportsMetadata = true
	h, data := request(path, input, true, nil, 200)
	var target struct {
		URL string `json:"url"`
	}
	must(json.Unmarshal(data, &target))
	u, err := url.Parse(target.URL)
	must(err)
	cookies := (&http.Response{Header: h}).Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteLaxMode || !strings.HasPrefix(cookies[0].Name, "__Host-") ||
		u.Query().Get("client_id") != id || u.Query().Get("redirect_uri") != testMCPCallback || u.Query().Get("state") == "" || u.Host != "mail.example" {
		t.Fatal("invalid OAuth redirect or cookie")
	}
	callback := "/api/mcp/oauth/callback?code=ok&state=" + url.QueryEscape(u.Query().Get("state"))
	request(callback, "", false, nil, 404)
	request(mcpclient.FastmailCallbackPath+"?code=ok&state="+url.QueryEscape(u.Query().Get("state")), "", false, cookies[0], 404)
	h, _ = request(callback, "", false, cookies[0], 303)
	if h.Get("Location") != "/mcp?authorized="+c.ID || h.Get("Cache-Control") != "no-store" {
		t.Fatal("callback lost the selected connection")
	}
	request(callback, "", false, cookies[0], 404)
	fm, err := svc.Create(ctx, scope, mcpclient.Draft{Label: "Mail", Domain: "personal", Endpoint: mcpclient.FastmailEndpoint})
	must(err)
	fmPath := "/api/mcp/connections/" + fm.ID
	fmInput := fmt.Sprintf(`{"revision":%d,"mode":"fastmail_mcp","token":"MCP-FIXTURE"}`, fm.Revision)
	request(fmPath+"/credentials", fmInput, false, nil, 401)
	request(fmPath+"/credentials", fmInput, true, nil, 204)
	request(fmPath+"/credentials", fmInput, true, nil, 409)
	_, detail := request(fmPath, "", true, nil, 200)
	if !strings.Contains(string(detail), `"auth_mode":"bearer"`) || strings.Contains(string(detail), "MCP-FIXTURE") {
		t.Fatal("expected saved bearer credential without token disclosure")
	}
	server.mcpOAuthRedirect = "http://localhost/api/mcp/oauth/callback"
	request(mcpclient.OAuthClientPath, "", false, nil, 404)
}
