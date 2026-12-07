package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// ReadBotIdentity reads all Bot API capability fields in a single bounded startup
// request. Keep token-bearing request URLs and untrusted response bodies out of logs.
func ReadBotIdentity(ctx context.Context, client *http.Client, token string, testEnvironment bool) (BotFullInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	endpoint := "https://api.telegram.org/bot" + token + "/"
	if testEnvironment {
		endpoint += "test/"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"getMe", http.NoBody)
	if err != nil {
		return BotFullInfo{}, errors.New("invalid request")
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
		switch {
		case errors.As(err, &proxyStatus):
			return BotFullInfo{}, proxyStatus
		case errors.Is(err, context.Canceled):
			return BotFullInfo{}, context.Canceled
		case errors.As(err, &timeout) && timeout.Timeout():
			return BotFullInfo{}, context.DeadlineExceeded
		default:
			return BotFullInfo{}, errors.New("network or TLS connection failed")
		}
	}
	defer resp.Body.Close() //nolint:errcheck // bounded read-only identity request
	if resp.StatusCode != http.StatusOK {
		return BotFullInfo{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var reply struct {
		OK     bool        `json:"ok"`
		Code   int         `json:"error_code"`
		Result BotFullInfo `json:"result"`
	}
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit || json.Unmarshal(data, &reply) != nil {
		return BotFullInfo{}, errors.New("invalid identity response")
	}
	if !reply.OK && reply.Code >= 400 && reply.Code <= 599 {
		return BotFullInfo{}, fmt.Errorf("API error %d", reply.Code)
	}
	if !reply.OK || reply.Result.ID <= 0 {
		return BotFullInfo{}, errors.New("missing bot identity")
	}
	return reply.Result, nil
}
