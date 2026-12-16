package skill

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"sync"
	"time"

	slackapi "github.com/slack-go/slack"
	"golang.org/x/oauth2"
	"google.golang.org/api/googleapi"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

type diagnosticCaptureKey struct{}
type diagnosticCapture struct {
	mu     sync.Mutex
	result *diagnostics.Result
}

type nativeActionKey struct{}
type nativeAction struct {
	mu         sync.Mutex
	action     DiagnosticAction
	dispatched bool
	blocked    *diagnostics.Result
}

// RecordDiagnostic records only a host-owned native result in the current invocation.
// It never reads tool text, registers an executor, changes authority or performs I/O.
func RecordDiagnostic(ctx context.Context, result diagnostics.Result) {
	capture, ok := ctx.Value(diagnosticCaptureKey{}).(*diagnosticCapture)
	if !ok || capture == nil || result.Validate() != nil {
		return
	}
	cloned := diagnostics.Normalize(result)
	capture.mu.Lock()
	capture.result = &cloned
	capture.mu.Unlock()
}

func capturedDiagnostic(ctx context.Context) *diagnostics.Result {
	capture, ok := ctx.Value(diagnosticCaptureKey{}).(*diagnosticCapture)
	if !ok || capture == nil {
		return nil
	}
	capture.mu.Lock()
	defer capture.mu.Unlock()
	if capture.result == nil {
		return nil
	}
	result := diagnostics.Normalize(*capture.result)
	return &result
}

// NativeAction installs a source-owned completion criterion for a reviewed builtin.
// Only reviewed source functions call it, after reviewing every friendly nil-error
// rejection branch. Generic Invoke never uses technical return as success proof.
func NativeAction(ctx context.Context, tool string, input json.RawMessage) (actionCtx context.Context, finish func(error)) {
	selected, reviewed := DiagnosticActionFor(tool, input)
	if !reviewed {
		if _, builtin := ReviewedDiagnosticDescriptor(tool); builtin {
			NativeBlocked(ctx, diagnostics.CategoryValidation, "invalid_input")
		}
		return ctx, func(error) {}
	}
	state := &nativeAction{action: selected}
	ctx = context.WithValue(ctx, nativeActionKey{}, state)
	return ctx, func(err error) {
		state.mu.Lock()
		defer state.mu.Unlock()
		if state.blocked != nil {
			RecordDiagnostic(ctx, *state.blocked)
			return
		}
		if err != nil {
			r := nativeErrorResult(err)
			r.DispatchScope = state.action.DispatchScope
			if state.dispatched {
				r.DispatchState = diagnostics.Dispatched
			}
			if state.action.Effect == diagnostics.EffectNone {
				r.EffectKind, r.EffectState = diagnostics.EffectNone, diagnostics.EffectStateNone
			}
			RecordDiagnostic(ctx, r)
			return
		}
		if state.action.Level != DiagnosticVerified {
			r := diagnostics.DefaultResult(nil)
			r.DispatchScope = state.action.DispatchScope
			r.EffectKind = state.action.Effect
			if r.EffectKind == diagnostics.EffectNone {
				r.EffectState = diagnostics.EffectStateNone
			}
			if state.dispatched {
				r.DispatchState = diagnostics.Dispatched
			}
			RecordDiagnostic(ctx, r)
			return
		}
		// This branch is a declared native source criterion: validated local
		// storage/decoder completion, or an API handler which checked its native
		// response/error. It is not available to arbitrary legacy implementations.
		r := diagnostics.Result{Outcome: diagnostics.OutcomeSucceeded, DispatchScope: state.action.DispatchScope, DispatchState: diagnostics.Dispatched, EffectKind: state.action.Effect, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationVerified, VerificationScope: state.action.VerificationScope, VerifierRef: state.action.Verifier, CheckedAt: time.Now().UTC()}
		if state.action.Effect != diagnostics.EffectNone {
			r.EffectState = diagnostics.EffectConfirmed
		}
		if state.action.Effect == diagnostics.EffectUnknown {
			r.EffectState = diagnostics.EffectStateUnknown
		}
		RecordDiagnostic(ctx, r)
	}
}

// NativeDispatch marks the actual native boundary without recording arguments.
func NativeDispatch(ctx context.Context) {
	if state, ok := ctx.Value(nativeActionKey{}).(*nativeAction); ok && state != nil {
		state.mu.Lock()
		state.dispatched = true
		state.mu.Unlock()
	}
}

// NativeBlocked records a reviewed predispatch configuration/policy/validation refusal.
func NativeBlocked(ctx context.Context, category diagnostics.Category, code string) {
	nativeBlocked(ctx, diagnostics.Cause{Category: category, Code: code})
}

// NativeValidationFailure records a source-confirmed local input rejection.
// Only reviewed closed codes are retained; input and library error text are not.
func NativeValidationFailure(ctx context.Context, code string) {
	nativeBlocked(ctx, diagnostics.Cause{Category: diagnostics.CategoryValidation, Code: code, RootCauseKnown: true})
}

func nativeBlocked(ctx context.Context, cause diagnostics.Cause) {
	r := diagnostics.Result{Outcome: diagnostics.OutcomeBlocked, DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationNotApplicable, Cause: &cause}
	if state, ok := ctx.Value(nativeActionKey{}).(*nativeAction); ok && state != nil {
		state.mu.Lock()
		defer state.mu.Unlock()

		state.blocked = &r
	}
	RecordDiagnostic(ctx, r)
}

// NativeFailure records a native failure even when a tool returns a neutral string.
func NativeFailure(ctx context.Context, err error) {
	r := nativeErrorResult(err)
	if state, ok := ctx.Value(nativeActionKey{}).(*nativeAction); ok && state != nil {
		state.mu.Lock()
		defer state.mu.Unlock()
		if state.dispatched {
			r.DispatchState = diagnostics.Dispatched
		}
		if state.action.Effect == diagnostics.EffectNone {
			r.EffectKind, r.EffectState = diagnostics.EffectNone, diagnostics.EffectStateNone
		}
		state.blocked = &r
	}
	RecordDiagnostic(ctx, r)
}

// NativeStatusFailure retains a native protocol status without retaining its body or URL.
func NativeStatusFailure(ctx context.Context, status int) {
	NativeFailure(ctx, &diagnosticStatusError{status: status})
}

type diagnosticStatusError struct{ status int }

func (*diagnosticStatusError) Error() string { return "native provider rejected the request" }

func nativeErrorResult(err error) diagnostics.Result {
	r := diagnostics.DefaultResult(err)
	if err == nil {
		return r
	}
	status := 0
	var protocol *diagnosticStatusError
	var googleError *googleapi.Error
	var oauthError *oauth2.RetrieveError
	var slackRate *slackapi.RateLimitedError
	var slackError slackapi.SlackErrorResponse
	var network net.Error
	var syntax *json.SyntaxError
	var unmarshal *json.UnmarshalTypeError
	var path *os.PathError
	var exit *exec.ExitError
	switch {
	case errors.As(err, &syntax), errors.As(err, &unmarshal):
		r.DispatchState, r.EffectKind, r.EffectState = diagnostics.NotDispatched, diagnostics.EffectNone, diagnostics.EffectStateNone
		r.Cause = &diagnostics.Cause{Category: diagnostics.CategoryValidation, Code: "invalid_input"}
	case errors.As(err, &exit):
		r.DispatchState = diagnostics.Dispatched
		r.Cause = &diagnostics.Cause{Category: diagnostics.CategoryLocalResource, Code: "native_failure"}
		code := int64(exit.ExitCode())
		if code >= 0 {
			r.Facts = []diagnostics.Fact{{Key: "exit_code", Number: &code, Visibility: diagnostics.VisibilityOwner, Provenance: "native_control"}}
		}
	case errors.As(err, &path):
		r.Cause = &diagnostics.Cause{Category: diagnostics.CategoryLocalResource, Code: "execution_unavailable"}
	case errors.As(err, &protocol):
		status = protocol.status
	case errors.As(err, &googleError):
		status = googleError.Code
	case errors.As(err, &oauthError) && oauthError.Response != nil:
		status = oauthError.Response.StatusCode
	case errors.As(err, &slackRate):
		status = 429
	case errors.As(err, &slackError):
		category, code := diagnostics.CategoryProvider, "provider_rejected"
		switch slackError.Err {
		case "invalid_auth", "not_authed", "token_revoked", "token_expired", "account_inactive":
			category, code = diagnostics.CategoryAuthentication, "authentication_failed"
		case "missing_scope", "no_permission", "restricted_action":
			category, code = diagnostics.CategoryAuthorization, "scope_missing"
		case "channel_not_found", "not_in_channel", "message_not_found":
			category, code = diagnostics.CategoryAuthorization, "access_unavailable"
		case "ratelimited":
			category, code = diagnostics.CategoryRateLimit, "provider_rate_limited"
		}
		r.Cause = &diagnostics.Cause{Category: category, Code: code}
		return r
	case errors.As(err, &network):
		r.Cause = &diagnostics.Cause{Category: diagnostics.CategoryNetwork, Code: "connect_failed"}
	}
	if status >= 100 && status <= 599 {
		r.DispatchState = diagnostics.Dispatched
		category, code := diagnostics.CategoryProvider, "provider_rejected"
		switch status {
		case 401:
			category, code = diagnostics.CategoryAuthentication, "authentication_failed"
		case 403:
			category, code = diagnostics.CategoryAuthorization, "scope_missing"
		case 404:
			category, code = diagnostics.CategoryAuthorization, "access_unavailable"
		case 429:
			category, code = diagnostics.CategoryRateLimit, "provider_rate_limited"
		case 500, 502, 503, 504:
			code = "provider_unavailable"
		}
		r.Cause = &diagnostics.Cause{Category: category, Code: code}
		n := int64(status)
		r.Facts = []diagnostics.Fact{{Key: "http_status", Number: &n, Visibility: diagnostics.VisibilityOwner, Provenance: "native_control"}}
	}
	return r
}

// NativeReserve admits one actual upstream send and marks its native boundary.
// Callers must invoke it for every HTTP request or SDK send, including retries.
func NativeReserve(ctx context.Context) error {
	if diagnostics.HasDispatchBudget(ctx) {
		if err := diagnostics.ReserveDispatch(ctx, 0); err != nil {
			return err
		}
	}
	NativeDispatch(ctx)
	return nil
}

// NativeIncomplete records a decoded provider response without its required identity.
func NativeIncomplete(ctx context.Context) {
	nativeIncomplete(ctx, diagnostics.OutcomeUnknown, diagnostics.CategoryProtocol)
}

// NativeProof records a source-validated bounded postcondition. A provider ack
// or protocol response never claims user delivery or an opaque business goal.
func NativeProof(ctx context.Context, scope diagnostics.VerificationScope, effect diagnostics.EffectKind, verifier string) {
	r := diagnostics.Result{Outcome: diagnostics.OutcomeSucceeded, DispatchState: diagnostics.Dispatched, EffectKind: effect, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationVerified, VerificationScope: scope, VerifierRef: verifier, CheckedAt: time.Now().UTC()}
	if effect != diagnostics.EffectNone {
		r.EffectState = diagnostics.EffectConfirmed
	}
	if effect == diagnostics.EffectUnknown {
		r.EffectState = diagnostics.EffectStateUnknown
	}
	nativeResult(ctx, r)
}

// NativePartial records a fanout with both usable results and missing data.
// It intentionally makes no claim that all requested providers were observed.
func NativePartial(ctx context.Context) {
	nativeIncomplete(ctx, diagnostics.OutcomePartial, diagnostics.CategoryProvider)
}

func nativeIncomplete(ctx context.Context, outcome diagnostics.Outcome, category diagnostics.Category) {
	r := diagnostics.DefaultResult(nil)
	r.Outcome, r.DispatchState = outcome, diagnostics.Dispatched
	r.Cause = &diagnostics.Cause{Category: category, Code: "incomplete_response"}
	// A missing response does not imply an ambiguous write for a reviewed read.
	// Keep the conservative default for opaque operations and mutations.
	if state, ok := ctx.Value(nativeActionKey{}).(*nativeAction); ok && state != nil && state.action.isReadback() {
		r.EffectKind, r.EffectState = diagnostics.EffectNone, diagnostics.EffectStateNone
	}
	nativeResult(ctx, r)
}

func (a DiagnosticAction) isReadback() bool {
	return a.Level == DiagnosticVerified && a.Effect == diagnostics.EffectNone && a.VerificationScope == diagnostics.VerifyResourceReadback
}

// IsPartialRead recognizes only reviewed actions that retain usable read data
// and omit failed branches' output. Callers must also check builtin identity,
// execution error and content before offering a text-only partial answer.
func IsPartialRead(name string, input json.RawMessage, d diagnostics.Result) bool {
	if d.Outcome != diagnostics.OutcomePartial || d.DispatchState != diagnostics.Dispatched ||
		d.EffectKind != diagnostics.EffectNone || d.EffectState != diagnostics.EffectStateNone ||
		d.Verification != diagnostics.VerificationUnverified || d.Cause == nil ||
		d.Cause.Category != diagnostics.CategoryProvider || d.Cause.Code != "incomplete_response" || d.Validate() != nil {
		return false
	}
	a, ok := DiagnosticActionFor(name, input)
	if !ok || !a.isReadback() {
		return false
	}
	switch name {
	case "exchange_rate":
		return true
	case "google_mail":
		return a.Action == "unread" || a.Action == "search" || a.Action == "summary"
	case "google_contacts":
		return a.Action == "search"
	case "tasks":
		var in struct {
			Action   string `json:"action"`
			Provider string `json:"provider"`
		}
		// Provider-specific lists pass through the child's diagnostic.
		return json.Unmarshal(input, &in) == nil && in.Action == a.Action &&
			(a.Action == "overview" || a.Action == "list" && in.Provider == "")
	}
	return false
}

func nativeResult(ctx context.Context, r diagnostics.Result) {
	if state, ok := ctx.Value(nativeActionKey{}).(*nativeAction); ok && state != nil {
		state.mu.Lock()
		state.blocked = &r
		state.mu.Unlock()
	}
	RecordDiagnostic(ctx, r)
}

// RecordNativeResult preserves a closed, trusted source result through its
// source completion hook; it never consumes or classifies tool response text.
func RecordNativeResult(ctx context.Context, result diagnostics.Result) {
	if result.Validate() != nil {
		return
	}
	nativeResult(ctx, diagnostics.Normalize(result))
}

// NativeCause records a closed source category when a native API deliberately
// replaces its private process/storage error with a safe public error.
func NativeCause(ctx context.Context, category diagnostics.Category, code string, dispatched bool) {
	r := diagnostics.DefaultResult(nil)
	r.Outcome = diagnostics.OutcomeFailed
	r.Cause = &diagnostics.Cause{Category: category, Code: code}
	if dispatched {
		r.DispatchState = diagnostics.Dispatched
	} else {
		r.DispatchState = diagnostics.NotDispatched
		r.EffectKind, r.EffectState = diagnostics.EffectNone, diagnostics.EffectStateNone
	}
	nativeResult(ctx, r)
}
