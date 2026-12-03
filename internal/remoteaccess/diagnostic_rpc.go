package remoteaccess

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/google/uuid"
)

const diagnosticPermitTTL = 2 * time.Second

var errDiagnosticUnavailable = errors.New("SSH diagnostic transport unavailable")

type diagnosticChallenge struct {
	ID        string    `json:"execution_id"`
	Binding   string    `json:"binding"`
	Index     int       `json:"index"`
	Stage     string    `json:"stage"`
	Hop       int       `json:"hop"`
	Nonce     string    `json:"nonce"`
	ExpiresAt time.Time `json:"expires_at"`
}
type diagnosticFrame struct {
	Challenge *diagnosticChallenge `json:"challenge,omitempty"`
	Reply     *workerReply         `json:"reply,omitempty"`
}
type diagnosticPending struct {
	challenge diagnosticChallenge
	allowed   chan struct{}
	consumed  bool
}

func validDiagnosticBinding(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 32 && len(value) == 64
}
func diagnosticStageName(index int) string {
	switch index {
	case 1:
		return "root_connect"
	case 2:
		return "authenticate"
	}
	return ""
}

func (t *RPCTransport) runDiagnostic(ctx context.Context, request TransportRequest) (TransportResult, error) {
	if len(request.Endpoints) != 1 || request.Command != "" || !validDiagnosticBinding(request.DiagnosticBinding) {
		return TransportResult{}, ErrDenied
	}
	if err := diagnosticStage(ctx, "worker_execute", 0); err != nil {
		return TransportResult{}, err
	}
	envelope := workerEnvelope{ID: uuid.NewString(), IssuedAt: time.Now().UTC(), Request: request}
	body, err := json.Marshal(envelope)
	if err != nil || len(body) > workerMaxBody {
		return TransportResult{}, ErrDenied
	}
	// This bounded stream deliberately starts no renewable lease, goroutine or
	// automatic retry. Every subsequent native stage requires a new permit.
	call, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, bytes.NewReader(body))
	if err != nil {
		return TransportResult{}, err
	}
	call.Header.Set("Content-Type", "application/json")
	call.Header.Set("X-Iulita-Signature", signature(t.key, body))
	response, err := t.client.Do(call)
	if err != nil {
		return TransportResult{}, errDiagnosticUnavailable
	}
	defer closeRPCResource(response.Body)
	if response.StatusCode != http.StatusOK {
		return TransportResult{}, ErrDenied
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, 64<<10))
	decoder.DisallowUnknownFields()
	next := 1
	for frames := 0; frames < 3; frames++ {
		var frame diagnosticFrame
		if err = decoder.Decode(&frame); err != nil {
			return TransportResult{}, errDiagnosticUnavailable
		}
		if frame.Challenge != nil && frame.Reply == nil {
			challenge := *frame.Challenge
			nonce, parseErr := uuid.Parse(challenge.Nonce)
			if parseErr != nil || nonce == uuid.Nil || nonce.String() != challenge.Nonce || challenge.ID != envelope.ID || challenge.Binding != request.DiagnosticBinding || challenge.Index != next || challenge.Stage != diagnosticStageName(next) || challenge.Hop != 1 || !challenge.ExpiresAt.After(time.Now()) || challenge.ExpiresAt.After(time.Now().Add(diagnosticPermitTTL+time.Second)) {
				return TransportResult{}, ErrDenied
			}
			// Reserve the control request and the native operation separately. Each
			// reservation revalidates the original caller/JWT, scope generation and
			// exact current native route/grant/credential binding before permission.
			if controlErr := diagnosticStage(ctx, "worker_permit", 1); controlErr != nil {
				return TransportResult{}, controlErr
			}
			if stageErr := diagnosticStage(ctx, challenge.Stage, challenge.Hop); stageErr != nil {
				return TransportResult{}, stageErr
			}
			if permitErr := t.sendDiagnosticPermit(ctx, challenge); permitErr != nil {
				return TransportResult{}, permitErr
			}
			next++
			continue
		}
		if frame.Reply == nil || frame.Challenge != nil {
			return TransportResult{}, ErrDenied
		}
		reply := *frame.Reply
		if reply.Result.ConnectionVerified && next != 3 {
			return TransportResult{}, ErrDenied
		}
		if reply.Failed {
			return reply.Result, errors.New("SSH diagnostic connection failed")
		}
		return reply.Result, nil
	}
	return TransportResult{}, ErrDenied
}

func (t *RPCTransport) sendDiagnosticPermit(ctx context.Context, challenge diagnosticChallenge) error {
	body, err := json.Marshal(challenge)
	if err != nil {
		return ErrDenied
	}
	permit, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(t.endpoint, "/execute")+"/diagnostic-permit", bytes.NewReader(body))
	if err != nil {
		return err
	}
	permit.Header.Set("Content-Type", "application/json")
	permit.Header.Set("X-Iulita-Signature", signature(t.key, body))
	response, err := t.client.Do(permit)
	if err != nil {
		return errDiagnosticUnavailable
	}
	defer closeRPCResource(response.Body)
	if response.StatusCode != http.StatusNoContent {
		return ErrDenied
	}
	return nil
}

func (h *WorkerHandler) diagnosticPermit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 2049))
	if err != nil || len(body) > 2048 || !validSignature(h.key, body, r.Header.Get("X-Iulita-Signature")) {
		http.Error(w, "permit denied", http.StatusUnauthorized)
		return
	}
	var challenge diagnosticChallenge
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&challenge) != nil || decoder.Decode(new(any)) != io.EOF {
		http.Error(w, "permit denied", http.StatusBadRequest)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	pending := h.diagnosticPending[challenge.ID]
	if pending == nil || pending.consumed || pending.challenge != challenge || !challenge.ExpiresAt.After(time.Now()) {
		http.Error(w, "permit unavailable", http.StatusConflict)
		return
	}
	pending.consumed = true
	close(pending.allowed)
	w.WriteHeader(http.StatusNoContent)
}

func (h *WorkerHandler) serveDiagnostic(w http.ResponseWriter, r *http.Request, envelope workerEnvelope) {
	request := envelope.Request
	if len(request.Endpoints) != 1 || request.Command != "" || request.File != nil || request.Background != nil || !validDiagnosticBinding(request.DiagnosticBinding) || request.Timeout <= 0 || request.Timeout > 30*time.Second || time.Since(envelope.IssuedAt) > workerLeaseTTL {
		http.Error(w, "diagnostic request denied", http.StatusBadRequest)
		return
	}
	address, err := netip.ParseAddr(request.Endpoints[0].Address)
	if err != nil || address.Zone() != "" || address.String() != request.Endpoints[0].Address {
		http.Error(w, "numeric destination required", http.StatusForbidden)
		return
	}
	allowed := false
	for _, prefix := range h.prefixes {
		if prefix.Contains(address.Unmap()) {
			allowed = true
			break
		}
	}
	if !allowed {
		http.Error(w, "destination denied", http.StatusForbidden)
		return
	}
	if err = h.claim(envelope.ID); err != nil {
		http.Error(w, "request unavailable", http.StatusConflict)
		return
	}
	ctx, cancel := context.WithDeadline(r.Context(), envelope.IssuedAt.Add(request.Timeout))
	defer cancel()
	w.Header().Set("Content-Type", "application/x-ndjson")
	encoder := json.NewEncoder(w)
	index := 0
	guard := diagnosticStageGuard(func(check context.Context, stage string, hop int) error {
		index++
		if check.Err() != nil || stage != diagnosticStageName(index) || hop != 1 {
			return ErrDenied
		}
		expires := time.Now().UTC().Add(diagnosticPermitTTL)
		if deadline, ok := ctx.Deadline(); ok && deadline.Before(expires) {
			expires = deadline
		}
		challenge := diagnosticChallenge{ID: envelope.ID, Binding: request.DiagnosticBinding, Index: index, Stage: stage, Hop: hop, Nonce: uuid.NewString(), ExpiresAt: expires}
		pending := &diagnosticPending{challenge: challenge, allowed: make(chan struct{})}
		h.mu.Lock()
		if h.diagnosticPending == nil {
			h.diagnosticPending = map[string]*diagnosticPending{}
		}
		h.diagnosticPending[envelope.ID] = pending
		h.mu.Unlock()
		defer func() {
			h.mu.Lock()
			if h.diagnosticPending[envelope.ID] == pending {
				delete(h.diagnosticPending, envelope.ID)
			}
			h.mu.Unlock()
		}()
		if encodeErr := encoder.Encode(diagnosticFrame{Challenge: &challenge}); encodeErr != nil {
			return errDiagnosticUnavailable
		}
		if flushErr := http.NewResponseController(w).Flush(); flushErr != nil {
			return errDiagnosticUnavailable
		}
		timer := time.NewTimer(time.Until(expires))
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-check.Done():
			return check.Err()
		case <-timer.C:
			return ErrDenied
		case <-pending.allowed:
		}
		if ctx.Err() != nil || !expires.After(time.Now()) {
			return ErrDenied
		}
		return nil
	})
	ctx = context.WithValue(ctx, diagnosticStageKey{}, guard)
	result, runErr := h.transport.Run(ctx, request)
	if encodeErr := encoder.Encode(diagnosticFrame{Reply: &workerReply{Result: result, Failed: runErr != nil}}); encodeErr != nil {
		return
	}
}
