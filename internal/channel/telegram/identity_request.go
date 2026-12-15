package telegram

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"
)

// Keep only a sanitized error and a bounded delay, never the request URL or
// the response that supplied the retry hint.
type temporaryIdentityError struct {
	error
	minimumDelay time.Duration
}

func (e temporaryIdentityError) Unwrap() error { return e.error }

// RetryableIdentityError reports whether a read-only Telegram startup request can be retried.
// The caller must also honor its own backoff and cancellation.
func RetryableIdentityError(err error) (minimumDelay time.Duration, retry bool) {
	var temporary temporaryIdentityError
	if errors.As(err, &temporary) {
		return temporary.minimumDelay, true
	}
	return 0, errors.Is(err, context.DeadlineExceeded)
}

func identityStatusError(err error, status int, header string, seconds int64) error {
	if !retryableStatus(status) {
		return err
	}
	return temporaryIdentityError{err, retryAfterDelay(header, seconds)}
}

func retryableStatus(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || (status >= 500 && status <= 599)
}

// Honor the longer of a Telegram flood limit and HTTP Retry-After.
func retryAfterDelay(header string, seconds int64) time.Duration {
	const maxDelay = 24 * time.Hour
	if n, parseErr := strconv.ParseInt(header, 10, 64); parseErr == nil {
		seconds = max(seconds, n)
	}
	delay := time.Duration(min(max(seconds, 0), int64(maxDelay/time.Second))) * time.Second
	if until, parseErr := http.ParseTime(header); parseErr == nil {
		delay = min(maxDelay, max(delay, time.Until(until)))
	}
	return delay
}

// ReadBotIdentity reads all Bot API capability fields in a single bounded startup
// request. Keep token-bearing request URLs and untrusted response bodies out of logs.
func ReadBotIdentity(ctx context.Context, client *http.Client, token string, testEnvironment bool) (BotFullInfo, error) {
	var identity BotFullInfo
	if err := readBotMetadata(ctx, client, token, testEnvironment, "getMe", &identity); err != nil {
		return BotFullInfo{}, err
	}
	if identity.ID <= 0 {
		return BotFullInfo{}, errors.New("missing bot identity")
	}
	return identity, nil
}

// Only the read-only startup probes can use this retry classification.
func readBotMetadata(ctx context.Context, client *http.Client, token string, testEnvironment bool, method string, result any) error {
	if method != "getMe" && method != "getWebhookInfo" {
		return errors.New("invalid request")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	endpoint := "https://api.telegram.org/bot" + token + "/"
	if testEnvironment {
		endpoint += "test/"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+method, http.NoBody)
	if err != nil {
		return errors.New("invalid request")
	}
	if client == nil {
		client = http.DefaultClient
	}
	probe := *client
	probe.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := probe.Do(req)
	if err != nil {
		var timeout net.Error
		var proxyStatus proxyStatusError
		var invalidCert *tls.CertificateVerificationError
		switch {
		case errors.As(err, &proxyStatus):
			return identityStatusError(proxyStatus, int(proxyStatus), "", 0)
		case errors.Is(err, context.Canceled):
			return context.Canceled
		case errors.As(err, &timeout) && timeout.Timeout():
			return context.DeadlineExceeded
		case errors.As(err, &invalidCert):
			return errors.New("network or TLS connection failed")
		default:
			return temporaryIdentityError{errors.New("network or TLS connection failed"), 0}
		}
	}
	defer resp.Body.Close() //nolint:errcheck // bounded read-only identity request
	header := resp.Header.Get("Retry-After")
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusTooManyRequests {
		return identityStatusError(fmt.Errorf("HTTP %d", resp.StatusCode), resp.StatusCode, header, 0)
	}
	var reply struct {
		OK         bool            `json:"ok"`
		Code       int             `json:"error_code"`
		Result     json.RawMessage `json:"result"`
		Parameters struct {
			RetryAfter int64 `json:"retry_after"`
		} `json:"parameters"`
	}
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	valid := err == nil && len(data) <= limit && json.Unmarshal(data, &reply) == nil
	if resp.StatusCode == http.StatusTooManyRequests {
		if !valid {
			reply.Parameters.RetryAfter = 0
		}
		return identityStatusError(errors.New("HTTP 429"), resp.StatusCode, header, reply.Parameters.RetryAfter)
	}
	if err != nil {
		return temporaryIdentityError{errors.New("invalid identity response"), 0}
	}
	if !valid {
		return errors.New("invalid identity response")
	}
	if !reply.OK && reply.Code >= 400 && reply.Code <= 599 {
		return identityStatusError(fmt.Errorf("API error %d", reply.Code), reply.Code, header, reply.Parameters.RetryAfter)
	}
	if !reply.OK || len(reply.Result) == 0 || string(reply.Result) == "null" {
		return errors.New("missing bot identity")
	}
	if json.Unmarshal(reply.Result, result) != nil {
		return errors.New("invalid identity response")
	}
	return nil
}
