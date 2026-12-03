package diagnostics

import (
	"context"
	"net/http"
)

type sendObserverKey struct{}

// WithSendObserver tracks admission to a native HTTP transport after durable
// budget authorization. It grants no authority and records no request content.
func WithSendObserver(ctx context.Context, observer func()) context.Context {
	return context.WithValue(ctx, sendObserverKey{}, observer)
}

type budgetTransport struct {
	ctx  context.Context
	base http.RoundTripper
}

// RoundTrip fences each actual HTTP send, including OAuth authentication retries.
func (t budgetTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if err := t.ctx.Err(); err != nil {
		return nil, err
	}
	if HasDispatchBudget(t.ctx) {
		if err := ReserveDispatch(t.ctx, 0); err != nil {
			return nil, err
		}
	}
	if observer, ok := t.ctx.Value(sendObserverKey{}).(func()); ok && observer != nil {
		observer()
	}
	return t.base.RoundTrip(request.Clone(t.ctx))
}

// BudgetHTTPClient preserves the native transport while binding every request
// to an existing durable diagnostic budget. Diagnostic redirects are disabled;
// ordinary traffic receives its original client unchanged.
func BudgetHTTPClient(ctx context.Context, client *http.Client) *http.Client {
	if client == nil {
		client = http.DefaultClient
	}
	if _, observed := ctx.Value(sendObserverKey{}).(func()); !HasDispatchBudget(ctx) && !observed {
		return client
	}
	clone := *client
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	clone.Transport = budgetTransport{ctx: ctx, base: base}
	clone.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &clone
}
