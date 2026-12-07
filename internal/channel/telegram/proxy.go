package telegram

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// CONNECT failures are returned by net/http as transport errors. Keep the
// numeric status without exposing the wrapped URL or proxy-supplied reason.
type proxyStatusError int

func (e proxyStatusError) Error() string { return fmt.Sprintf("proxy CONNECT HTTP %d", int(e)) }

// NewHTTPClient clones the deployment transport only for an explicit override.
// Other clients may already be using the original transport and its connections.
func NewHTTPClient(base *http.Client, override string) (*http.Client, error) {
	if override == "" {
		return base, nil
	}
	u, err := url.Parse(override)
	invalid := errors.New("telegram.proxy_url must be an HTTP(S) proxy origin")
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.HasSuffix(u.Host, ":") {
		return nil, invalid
	}
	if port := u.Port(); port != "" {
		value, parseErr := strconv.ParseUint(port, 10, 16)
		if parseErr != nil || value == 0 {
			return nil, invalid
		}
	}
	if base == nil {
		base = &http.Client{Timeout: 100 * time.Second} // same fallback as telegram.New
	}
	transport := base.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	standard, ok := transport.(*http.Transport)
	if !ok || standard == nil {
		return nil, errors.New("telegram.proxy_url requires a configurable HTTP transport")
	}
	clone := standard.Clone()
	clone.Proxy = http.ProxyURL(u)
	originalConnect := clone.OnProxyConnectResponse
	clone.OnProxyConnectResponse = func(ctx context.Context, proxy *url.URL, request *http.Request, response *http.Response) error {
		if originalConnect != nil {
			if hookErr := originalConnect(ctx, proxy, request, response); hookErr != nil {
				return hookErr
			}
		}
		if response.StatusCode != http.StatusOK {
			return proxyStatusError(response.StatusCode)
		}
		return nil
	}
	client := *base
	client.Transport = clone
	return &client, nil
}
