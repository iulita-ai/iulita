package mcpclient

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

// ErrOAuthManualRequired means the owner must specify an issuer and a registered client.
var ErrOAuthManualRequired = errors.New("MCP OAuth requires a manually configured issuer and client ID")

// OAuthBinding contains encrypted owner-specific OAuth material; SDK OAuth and
// credential fallback are deliberately not used.
type OAuthBinding struct {
	RequireIssuer bool      `json:"require_issuer"`
	Issuer        string    `json:"issuer"`
	ClientID      string    `json:"client_id"`
	Resource      string    `json:"resource"`
	TokenEndpoint string    `json:"token_endpoint"`
	RefreshToken  string    `json:"refresh_token,omitempty"`
	Scopes        string    `json:"scopes"`
	Expiry        time.Time `json:"expiry"`
}

type authorizationMetadata struct {
	RequireIssuer           bool            `json:"authorization_response_iss_parameter_supported"`
	ClientMetadataSupported json.RawMessage `json:"client_id_metadata_document_supported"`
	Issuer                  string          `json:"issuer"`
	AuthorizationEndpoint   string          `json:"authorization_endpoint"`
	TokenEndpoint           string          `json:"token_endpoint"`
	Challenges              []string        `json:"code_challenge_methods_supported"`
}

// OAuthStart selects either the installation's public metadata document or
// a preregistered client at an explicitly chosen issuer.
type OAuthStart struct {
	Automatic bool   `json:"automatic,omitempty"`
	ClientID  string `json:"client_id"`
	Issuer    string `json:"issuer"`
	Scopes    string `json:"scopes"`
	Revision  int64  `json:"revision"`
}

// OAuthSetup contains the public registration and scopes from a completed sign-in.
// Never serialize the binding itself, which also holds the refresh token.
type OAuthSetup struct {
	Issuer   string `json:"issuer"`
	ClientID string `json:"client_id"`
	Scopes   string `json:"scopes"`
}

// DashboardDetail is exclusive to the authenticated connection detail page.
// Keep the form fields out of Connection, shared with tools and stored records.
type DashboardDetail struct {
	Connection
	OAuthSetup *OAuthSetup `json:"oauth_setup,omitempty"`
}

// DashboardConnection reads the owner's connection and sign-in form under one
// lock so a concurrent edit cannot attach old OAuth settings to a new endpoint.
func (s *Service) DashboardConnection(ctx context.Context, sc Scope, id string) (DashboardDetail, error) {
	if sc.CallerID != "dashboard" || s.admit(ctx, sc) != nil {
		return DashboardDetail{}, ErrDenied
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.getLocked(sc, id)
	if err != nil {
		return DashboardDetail{}, err
	}
	detail := DashboardDetail{Connection: s.safeConnectionLocked(c, true)}
	if b := c.OAuth; b != nil && c.AuthMode == "oauth" && b.ClientID != "" && s.policy.Enabled && s.oauthBindingAllowedLocked(c, b) {
		detail.OAuthSetup = &OAuthSetup{Issuer: b.Issuer, ClientID: b.ClientID, Scopes: b.Scopes}
	}
	return detail, nil
}

// OAuthFlow binds a one-shot browser authorization to its owner, cookie and policy epoch.
type OAuthFlow struct {
	State          string       `json:"state"`
	Owner          string       `json:"owner"`
	ConnectionID   string       `json:"connection_id"`
	Generation     int64        `json:"generation"`
	PolicyRevision int64        `json:"policy_revision"`
	Verifier       string       `json:"verifier"`
	CookieHash     string       `json:"cookie_hash"`
	Redirect       string       `json:"redirect"`
	Binding        OAuthBinding `json:"binding"`
	ExpiresAt      time.Time    `json:"expires_at"`
	Used           bool         `json:"used"`
}

// An encrypted flow or refresh token may outlive a deployment policy change.
// Check the resource as well as the separate authorization server before
// sending credentials and before accepting its response.
func (s *Service) oauthBindingAllowedLocked(c *storedConnection, b *OAuthBinding) bool {
	return c.Transport == "http" && c.Endpoint == b.Resource &&
		s.originAllowedLocked(b.Resource) && s.originAllowedLocked(b.Issuer) &&
		s.originAllowedLocked(b.TokenEndpoint)
}

// RefreshAuth serializes token rotation per connection. A refresh never enables
// a disconnected connection, widens scopes or replays a tool invocation.
func (s *Service) RefreshAuth(ctx context.Context, sc Scope, id string) error {
	_, err := s.refreshAuth(ctx, sc, id, 0, false)
	return err
}

func (s *Service) refreshAuth(ctx context.Context, sc Scope, id string, revision int64, allowDisabled bool) (int64, error) {
	if s.admit(ctx, sc) != nil {
		return 0, ErrDenied
	}
	ctx, done, err := s.networkWork(ctx, id)
	if err != nil {
		return 0, err
	}
	defer done()
	for {
		s.mu.Lock()
		c, e := s.getLocked(sc, id)
		if e != nil {
			s.mu.Unlock()
			return 0, e
		}
		if revision != 0 && c.Revision != revision {
			s.mu.Unlock()
			return 0, ErrConflict
		}
		if diagnosticAction(ctx) && s.diagnosticBusyLocked(id) {
			s.mu.Unlock()
			return 0, ErrBusy
		}
		if !allowDisabled && c.Desired != "enabled" {
			s.mu.Unlock()
			return 0, ErrUnavailable
		}
		if c.AuthState == "refresh_failed" || c.AuthState == "refresh_pending" && s.refreshing[id] == nil {
			s.mu.Unlock()
			return 0, ErrUnavailable
		}
		if c.OAuth == nil || c.OAuth.Expiry.IsZero() || time.Until(c.OAuth.Expiry) > 30*time.Second {
			currentRevision := c.Revision
			s.mu.Unlock()
			return currentRevision, nil
		}
		if !s.oauthBindingAllowedLocked(c, c.OAuth) {
			s.mu.Unlock()
			return 0, ErrOriginDenied
		}
		if pending := s.refreshing[id]; pending != nil {
			s.mu.Unlock()
			select {
			case <-pending:
				continue
			case <-ctx.Done():
				return 0, ErrUnavailable
			}
		}
		if c.OAuth.RefreshToken == "" || !s.policy.Enabled {
			c.AuthState = "expired"
			c.Revision++
			saveErr := s.saveLocked(sc.OwnerID, id, "connection", c, "oauth_refresh")
			if saveErr != nil {
				s.mu.Unlock()
				return 0, saveErr
			}
			s.mu.Unlock()
			return 0, ErrUnavailable
		}
		// Persist uncertainty before a rotating-token POST. A crash must not
		// restore an apparently reusable token from the old canonical snapshot.
		c.AuthState = "refresh_pending"
		c.Revision++
		if saveErr := s.saveLocked(sc.OwnerID, id, "connection", c, "oauth_refresh"); saveErr != nil {
			s.mu.Unlock()
			return 0, saveErr
		}
		wait := make(chan struct{})
		s.refreshing[id] = wait
		binding := *c.OAuth
		gen := c.Generation
		policyRevision := s.policy.Revision
		s.mu.Unlock()
		var token struct {
			Access  string `json:"access_token"`
			Refresh string `json:"refresh_token"`
			Type    string `json:"token_type"`
			Expires int64  `json:"expires_in"`
			Scope   string `json:"scope"`
		}
		var sent atomic.Bool
		observed := diagnostics.WithSendObserver(ctx, func() { sent.Store(true) })
		err := s.authHTTP(observed, "POST", binding.TokenEndpoint, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {binding.RefreshToken}, "client_id": {binding.ClientID}, "resource": {binding.Resource}}, &token)
		if token.Access == "" || !strings.EqualFold(token.Type, "Bearer") || len(token.Access) > 16384 || strings.ContainsAny(token.Access, "\r\n") || (token.Expires < 1 || token.Expires > 31536000) {
			err = ErrUnavailable
		}
		if token.Scope != "" && !sameScopes(token.Scope, binding.Scopes) {
			err = ErrDenied
		}
		s.mu.Lock()
		delete(s.refreshing, id)
		close(wait)
		c, e = s.getLocked(sc, id)
		if e != nil || c.Generation != gen || !s.policy.Enabled || s.policy.Revision != policyRevision || !s.oauthBindingAllowedLocked(c, &binding) {
			s.mu.Unlock()
			return 0, ErrConflict
		}
		if err != nil {
			c.AuthState = "refresh_failed"
			if !sent.Load() {
				c.AuthState = "valid"
			}
			c.Revision++
			saveErr := s.saveLocked(sc.OwnerID, id, "connection", c, "oauth_refresh")
			if saveErr != nil {
				s.mu.Unlock()
				return 0, saveErr
			}
			s.mu.Unlock()
			return 0, ErrUnavailable
		}
		s.stopLocked(id)
		c.Token = token.Access
		c.Secret = token.Access
		c.OAuth.Expiry = time.Now().Add(time.Duration(token.Expires) * time.Second)
		if token.Refresh != "" {
			c.OAuth.RefreshToken = token.Refresh
		}
		c.AuthState = "valid"
		c.Revision++
		c.Generation++
		err = s.saveLocked(sc.OwnerID, id, "connection", c, "oauth_refresh")
		currentRevision := c.Revision
		s.mu.Unlock()
		return currentRevision, err
	}
}
func sameScopes(a, b string) bool {
	x := map[string]bool{}
	for _, s := range strings.Fields(a) {
		x[s] = true
	}
	y := map[string]bool{}
	for _, s := range strings.Fields(b) {
		y[s] = true
	}
	if len(x) != len(y) {
		return false
	}
	for k := range x {
		if !y[k] {
			return false
		}
	}
	return true
}

func nonce() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("secure randomness unavailable")
	}
	return base64.RawURLEncoding.EncodeToString(b)
}
func digest(v string) string {
	sum := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (s *Service) authResponse(ctx context.Context, method, endpoint string, form url.Values) (*http.Response, error) {
	if _, e := validateEndpoint(endpoint); e != nil {
		return nil, ErrDenied
	}
	s.mu.Lock()
	allowed := s.originAllowedLocked(endpoint) && s.policy.Enabled
	s.mu.Unlock()
	if !allowed {
		return nil, ErrDenied
	}
	p, ok := s.protocol.(*SDKProtocol)
	if !ok || p.Transport == nil {
		return nil, ErrUnavailable
	}
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	r, e := http.NewRequestWithContext(ctx, method, endpoint, body)
	if e != nil {
		return nil, ErrInvalid
	}
	r.Header.Set("Accept", "application/json")
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	client := &http.Client{Transport: p.Transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return ErrDenied }}
	response, e := diagnostics.BudgetHTTPClient(ctx, client).Do(r)
	if e != nil {
		return nil, ErrUnavailable
	}
	return response, nil
}

func (s *Service) authHTTP(ctx context.Context, method, endpoint string, form url.Values, out any) error {
	response, e := s.authResponse(ctx, method, endpoint, form)
	if e != nil {
		return e
	}
	defer closeQuietly(response.Body)
	b, e := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if e != nil || response.StatusCode != 200 || validJSON(b, 1<<20) != nil {
		return ErrUnavailable
	}
	if json.Unmarshal(b, out) != nil {
		return ErrUnavailable
	}
	return nil
}

// Fastmail requires a registered client for a public HTTPS callback, even when
// its authorization metadata advertises URL-based clients for native apps.
func fastmailRegistration(issuer, clientID string) bool {
	return issuer == fastmailIssuer && clientID != "" && strings.TrimSpace(clientID) == clientID &&
		!strings.ContainsAny(clientID, "\r\n") && !strings.Contains(clientID, "://")
}

// BeginOAuth never registers a client dynamically. Automatic selection requires a
// single trusted issuer that explicitly accepts client ID metadata documents.
func (s *Service) BeginOAuth(ctx context.Context, sc Scope, id string, in OAuthStart, redirect, cookie string) (string, error) {
	if s.admit(ctx, sc) != nil || sc.CallerID != "dashboard" || cookie == "" || len(in.Scopes) > 2048 {
		return "", ErrDenied
	}
	if in.Automatic {
		if in.ClientID != "" || in.Issuer != "" {
			return "", ErrInvalid
		}
		clientID, err := OAuthClientID(redirect)
		if err != nil {
			return "", err
		}
		in.ClientID = clientID
	}
	if in.ClientID == "" || len(in.ClientID) > 2048 {
		return "", ErrDenied
	}
	ctx, done, workErr := s.networkWork(ctx, id)
	if workErr != nil {
		return "", workErr
	}
	defer done()
	u, e := validateEndpoint(redirect)
	if e != nil || u.RawQuery != "" {
		return "", ErrInvalid
	}
	var issuer *url.URL
	if !in.Automatic {
		issuer, e = validateEndpoint(in.Issuer)
		if e != nil || issuer.RawQuery != "" {
			return "", ErrInvalid
		}
	}
	s.mu.Lock()
	c, e := s.getLocked(sc, id)
	if e != nil {
		s.mu.Unlock()
		return "", e
	}
	if c.Revision != in.Revision {
		s.mu.Unlock()
		return "", ErrConflict
	}
	if c.Transport != "http" {
		s.mu.Unlock()
		return "", ErrInvalid
	}
	if !s.originAllowedLocked(c.Endpoint) || (!in.Automatic && !s.originAllowedLocked(in.Issuer)) {
		s.mu.Unlock()
		return "", ErrOriginDenied
	}
	gen := c.Generation
	policyRevision := s.policy.Revision
	resource := c.Endpoint
	s.mu.Unlock()
	if resource == FastmailEndpoint {
		if in.Automatic || !fastmailRegistration(in.Issuer, in.ClientID) {
			return "", ErrOAuthManualRequired
		}
		redirect, e = FastmailRedirect(redirect)
		if e != nil {
			return "", e
		}
	}
	var protected struct {
		Resource string   `json:"resource"`
		Servers  []string `json:"authorization_servers"`
		Scopes   []string `json:"scopes_supported"`
	}
	resourceURL, parseErr := url.Parse(resource)
	if parseErr != nil {
		return "", ErrInvalid
	}
	protectedURL := resourceURL.Scheme + "://" + resourceURL.Host + "/.well-known/oauth-protected-resource" + resourceURL.Path
	// Probe without credentials. A challenge-provided URL takes precedence and
	// still has to pass the same deployment allowlist and destination checks.
	challengeURL, challengeScopes := "", ""
	if response, err := s.authResponse(ctx, "GET", resource, nil); err == nil {
		if err := response.Body.Close(); err != nil {
			return "", ErrUnavailable
		}
		if response.StatusCode == http.StatusUnauthorized {
			challenges, err := oauthex.ParseWWWAuthenticate(response.Header.Values("WWW-Authenticate"))
			if err != nil {
				return "", ErrInvalid
			}
			seenBearer := false
			for _, challenge := range challenges {
				if challenge.Scheme != "bearer" {
					continue
				}
				if in.Automatic && seenBearer {
					return "", ErrOAuthManualRequired
				}
				seenBearer = true
				challengeURL = challenge.Params["resource_metadata"]
				challengeScopes = challenge.Params["scope"]
				if challengeURL != "" && !in.Automatic {
					break
				}
			}
		}
	}
	if challengeURL != "" {
		if err := s.authHTTP(ctx, "GET", challengeURL, nil, &protected); err != nil {
			return "", err
		}
	} else if err := s.authHTTP(ctx, "GET", protectedURL, nil, &protected); err != nil {
		protected.Resource = ""
		protected.Servers = nil
		protected.Scopes = nil
		if err := s.authHTTP(ctx, "GET", resourceURL.Scheme+"://"+resourceURL.Host+"/.well-known/oauth-protected-resource", nil, &protected); err != nil {
			return "", err
		}
	}
	if protected.Resource != resource {
		return "", ErrDenied
	}
	if in.Scopes == "" {
		in.Scopes = challengeScopes
		// scopes_supported is a list of possible grants, not a request for all of them.
		if in.Scopes == "" && !in.Automatic {
			in.Scopes = strings.Join(protected.Scopes, " ")
		}
		if len(in.Scopes) > 2048 {
			return "", ErrInvalid
		}
	}
	if in.Automatic {
		if len(protected.Servers) != 1 {
			return "", ErrOAuthManualRequired
		}
		in.Issuer = protected.Servers[0]
		issuer, e = validateEndpoint(in.Issuer)
		if e != nil || issuer.RawQuery != "" || issuer.ForceQuery {
			return "", ErrOAuthManualRequired
		}
		s.mu.Lock()
		allowed := s.originAllowedLocked(in.Issuer)
		s.mu.Unlock()
		if !allowed {
			return "", ErrOriginDenied
		}
	} else if !slices.Contains(protected.Servers, in.Issuer) {
		return "", ErrDenied
	}
	var metadata authorizationMetadata
	origin := issuer.Scheme + "://" + issuer.Host
	path := strings.TrimSuffix(issuer.Path, "/")
	urls := []string{origin + "/.well-known/oauth-authorization-server" + path, origin + "/.well-known/openid-configuration" + path}
	if path != "" {
		urls = append(urls, origin+path+"/.well-known/openid-configuration")
	}
	discovered := false
	for _, endpoint := range urls {
		metadata = authorizationMetadata{}
		if err := s.authHTTP(ctx, "GET", endpoint, nil, &metadata); err == nil {
			discovered = true
			break
		}
	}
	if !discovered {
		return "", ErrUnavailable
	}
	if metadata.Issuer != in.Issuer {
		return "", ErrDenied
	}
	if in.Automatic && string(metadata.ClientMetadataSupported) != "true" {
		return "", ErrOAuthManualRequired
	}
	if !slices.Contains(metadata.Challenges, "S256") {
		return "", ErrDenied
	}
	for _, endpoint := range []string{metadata.AuthorizationEndpoint, metadata.TokenEndpoint} {
		if _, e = validateEndpoint(endpoint); e != nil {
			return "", ErrDenied
		}
	}
	flow := OAuthFlow{State: nonce(), Owner: sc.OwnerID, ConnectionID: id, Generation: gen, PolicyRevision: policyRevision, Verifier: nonce(), CookieHash: digest(cookie), Redirect: redirect, Binding: OAuthBinding{RequireIssuer: metadata.RequireIssuer, Issuer: in.Issuer, ClientID: in.ClientID, Resource: resource, TokenEndpoint: metadata.TokenEndpoint, Scopes: in.Scopes}, ExpiresAt: time.Now().Add(10 * time.Minute)}
	s.mu.Lock()
	current, e := s.getLocked(sc, id)
	if e != nil || current.Generation != gen || s.policy.Revision != policyRevision {
		s.mu.Unlock()
		return "", ErrConflict
	}
	if !s.oauthBindingAllowedLocked(current, &flow.Binding) || !s.originAllowedLocked(metadata.AuthorizationEndpoint) {
		s.mu.Unlock()
		return "", ErrOriginDenied
	}
	pending := 0
	for _, flow := range s.oauthExpiry {
		if flow.owner == sc.OwnerID && time.Now().Before(flow.expires) {
			pending++
		}
	}
	if pending >= 20 {
		s.mu.Unlock()
		return "", ErrBusy
	}
	e = s.saveLocked(sc.OwnerID, "oauth-"+digest(flow.State), "oauth", flow, "oauth_state")
	s.mu.Unlock()
	if e != nil {
		return "", e
	}
	authURL, parseErr := url.Parse(metadata.AuthorizationEndpoint)
	if parseErr != nil {
		return "", ErrInvalid
	}
	q := authURL.Query()
	q.Set("response_type", "code")
	q.Set("client_id", in.ClientID)
	q.Set("redirect_uri", redirect)
	if in.Automatic && in.Scopes == "" {
		q.Del("scope")
	} else {
		q.Set("scope", in.Scopes)
	}
	q.Set("state", flow.State)
	q.Set("resource", resource)
	q.Set("code_challenge", digest(flow.Verifier))
	q.Set("code_challenge_method", "S256")
	authURL.RawQuery = q.Encode()
	return authURL.String(), nil
}

// FinishOAuth consumes browser state once before exchanging an owner-bound code.
func (s *Service) FinishOAuth(ctx context.Context, state, code, issuer, cookie string) error {
	_, err := s.FinishOAuthConnection(ctx, state, code, issuer, cookie)
	return err
}

// FinishOAuthConnection returns the bound connection ID only after the new
// credentials have been saved and the browser state consumed.
func (s *Service) FinishOAuthConnection(ctx context.Context, state, code, issuer, cookie string) (string, error) {
	return s.FinishOAuthAt(ctx, state, code, issuer, cookie, oauthCallbackPath)
}

// A Fastmail code must arrive on its dedicated route, including when a legacy
// flow for the shared callback was still pending at upgrade time.
func (flow *OAuthFlow) acceptsCallback(callbackPath string) bool {
	dedicated := strings.HasSuffix(flow.Redirect, FastmailCallbackPath)
	if flow.Binding.Resource == FastmailEndpoint {
		return callbackPath == FastmailCallbackPath && dedicated &&
			fastmailRegistration(flow.Binding.Issuer, flow.Binding.ClientID)
	}
	return callbackPath == oauthCallbackPath && !dedicated
}

// FinishOAuthAt checks the dashboard route against the owner-bound flow before
// consuming state or sending the authorization code to the token endpoint.
func (s *Service) FinishOAuthAt(ctx context.Context, state, code, issuer, cookie, callbackPath string) (string, error) {
	if len(state) > 128 || len(code) > 8192 || state == "" || code == "" || cookie == "" {
		return "", ErrDenied
	}
	row, e := s.repo.GetMCPOAuthFlow(ctx, "oauth-"+digest(state))
	if e != nil {
		return "", ErrDenied
	}
	p, err := s.vault.OpenPrivate(row.Payload)
	var flow OAuthFlow
	if err != nil || json.Unmarshal([]byte(p), &flow) != nil || row.OwnerID != flow.Owner || !flow.acceptsCallback(callbackPath) {
		return "", ErrDenied
	}
	flowRevision := row.Revision
	if flow.Used || time.Now().After(flow.ExpiresAt) || flow.CookieHash != digest(cookie) || (issuer != "" && flow.Binding.Issuer != issuer) || (issuer == "" && flow.Binding.RequireIssuer) {
		return "", ErrDenied
	}
	sc := Scope{OwnerID: flow.Owner, CallerID: "dashboard", Private: true}
	if s.admit(ctx, sc) != nil {
		return "", ErrDenied
	}
	ctx, done, workErr := s.networkWork(ctx, flow.ConnectionID)
	if workErr != nil {
		return "", workErr
	}
	defer done()
	s.mu.Lock()
	c, e := s.getLocked(sc, flow.ConnectionID)
	if e != nil || c.Generation != flow.Generation || !s.policy.Enabled || s.policy.Revision != flow.PolicyRevision || s.revisions["oauth-"+digest(state)] != flowRevision {
		s.mu.Unlock()
		return "", ErrConflict
	}
	if !s.oauthBindingAllowedLocked(c, &flow.Binding) {
		s.mu.Unlock()
		return "", ErrOriginDenied
	}
	flow.Used = true
	if requestErr := s.saveLocked(flow.Owner, "oauth-"+digest(state), "oauth", flow, "oauth_state"); requestErr != nil {
		s.mu.Unlock()
		return "", requestErr
	}
	s.mu.Unlock()
	var token struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Type    string `json:"token_type"`
		Expires int64  `json:"expires_in"`
		Scope   string `json:"scope"`
	}
	if requestErr := s.authHTTP(ctx, "POST", flow.Binding.TokenEndpoint, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {flow.Binding.ClientID}, "redirect_uri": {flow.Redirect}, "code_verifier": {flow.Verifier}, "resource": {flow.Binding.Resource}}, &token); requestErr != nil {
		return "", requestErr
	}
	if token.Access == "" || !strings.EqualFold(token.Type, "Bearer") || strings.ContainsAny(token.Access, "\r\n") || len(token.Access) > 16384 || token.Scope != "" && !sameScopes(token.Scope, flow.Binding.Scopes) {
		return "", ErrDenied
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, e = s.getLocked(sc, flow.ConnectionID)
	if e != nil || c.Generation != flow.Generation || !s.policy.Enabled || s.policy.Revision != flow.PolicyRevision || !s.oauthBindingAllowedLocked(c, &flow.Binding) {
		return "", ErrConflict
	}
	s.stopLocked(c.ID)
	c.Token = token.Access
	c.Secret = token.Access
	c.AuthMode = "oauth"
	c.AuthState = "valid"
	c.SecretHeaders = nil
	c.Headers = nil
	flow.Binding.RefreshToken = token.Refresh
	if token.Expires > 0 && token.Expires <= 31536000 {
		flow.Binding.Expiry = time.Now().Add(time.Duration(token.Expires) * time.Second)
	}
	if token.Scope != "" {
		flow.Binding.Scopes = token.Scope
	}
	c.OAuth = &flow.Binding
	c.Generation++
	c.Revision++
	c.DiagnosticEpoch++
	c.Desired = "disabled"
	c.Health = "stopped"
	// The catalog check used the previous credentials. Clear both fields so
	// reload cannot mistake a failed first probe for a successful empty catalog.
	c.ErrorCode = ""
	c.CheckedAt = time.Time{}
	for i := range c.Items {
		c.Items[i].Allowed = false
	}
	if err := s.saveLocked(sc.OwnerID, c.ID, "connection", c, "oauth_authorized"); err != nil {
		return "", err
	}
	return c.ID, nil
}
