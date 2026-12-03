// Package diagnosticruntime binds reviewed checks and repairs to native owner
// authority. It never accepts executable code, URLs, credentials or model text.
package diagnosticruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/mcpclient"
	"github.com/iulita-ai/iulita/internal/modelruntime"
	"github.com/iulita-ai/iulita/internal/remoteaccess"
)

// Target selects an opaque current native resource or a scoped attempt record.
// OperationID means an attempt ID, never an unscoped search across conversations.
type Target struct {
	OperationID  string `json:"operation_id,omitempty"`
	ResourceKind string `json:"resource_kind,omitempty"`
	ResourceRef  string `json:"resource_ref,omitempty"`
}

// Request asks the host to select a plan; clients cannot provide check IDs,
// prices, steps, principals, executable parameters or authority revisions.
type Request struct {
	Target         Target `json:"target"`
	Intent         string `json:"intent"`
	IdempotencyKey string `json:"idempotency_key"`
}

// Capability explains one server-owned check available for this exact target.
type Capability struct {
	ID                   string             `json:"id"`
	Family               diagnostics.Family `json:"family"`
	Repair               bool               `json:"repair"`
	External             bool               `json:"external"`
	MaxDispatches        int                `json:"max_dispatches"`
	AdditionalCostMicros int64              `json:"additional_cost_micros"`
	CostKnown            bool               `json:"cost_known"`
	Supported            bool               `json:"supported"`
	Reason               string             `json:"reason,omitempty"`
}

// Capabilities is scoped to an existing authorized resource, not a global
// integration inventory. No missing/foreign connection count is returned.
type Capabilities struct {
	Active   bool         `json:"active"`
	Recovery bool         `json:"recovery"`
	Target   Target       `json:"target"`
	Checks   []Capability `json:"checks"`
}

// Dependencies supplies native control planes and the current application
// principal/lifecycle checker. The checker must not perform an external request.
type Dependencies struct {
	ObserveCheckOutcome func(diagnostics.CheckOutcome)
	Repository          diagnostics.Repository
	Cipher              diagnostics.Cipher
	MCP                 *mcpclient.Service
	RemoteAccess        *remoteaccess.Service
	Models              *modelruntime.Manager
	AuthorizeScope      func(context.Context, diagnostics.Scope) error
	Providers           map[string]NativeProvider
	// MCPReadCostKnown permits only a reviewed zero-charge protocol contract
	// installed by host code. Generic servers default to unknown cost.
	MCPReadCostKnown func(context.Context, diagnostics.Scope, string) bool
	// NativeMCPScope returns authenticated adapter authority, never a caller
	// selected by a target, model argument or diagnostic record.
	NativeMCPScope func(context.Context, diagnostics.Scope) (mcpclient.Scope, error)
}

// NativeState contains reviewed metadata from an existing provider boundary.
type NativeState struct {
	BindingRevision string
	Configured      bool
	Authorized      bool
	Healthy         bool
	RefreshPossible bool
}

// NativeProvider is installed by trusted bootstrap code, never manifests or
// model input. State must be local/authorized. Refresh preserves the provider's
// existing grant and reserves every actual send through the supplied context.
type NativeProvider struct {
	Family               diagnostics.Family
	State                func(context.Context, diagnostics.Scope, string) (NativeState, error)
	Refresh              func(context.Context, diagnostics.Scope, string) error
	VerifyRefresh        func(context.Context, diagnostics.Scope, string) (bool, error)
	MaxRefreshDispatches int
}

// Options preserves independent explicit activation and bounded lifetimes.
type Options struct {
	Active           bool
	Recovery         bool
	ExecutionTimeout time.Duration
	TTL              time.Duration
	Clock            func() time.Time
}

type admissionWindow struct {
	start time.Time
	count int
}
type consentKey struct{}
type consent struct {
	id, hash string
	scope    diagnostics.Scope
}

// Runtime selects and executes only registered native contracts.
type Runtime struct {
	closed  atomic.Bool
	deps    Dependencies
	options Options
	plans   *diagnostics.PlanService
	mu      sync.Mutex
	owners  map[string]admissionWindow
	process admissionWindow
}

// New installs reviewed definitions and requires durable encrypted control state.
func New(deps Dependencies, options Options) (*Runtime, error) {
	control, ok := deps.Repository.(diagnostics.ControlRepository)
	if !ok || deps.Cipher == nil || deps.AuthorizeScope == nil {
		return nil, diagnostics.ErrUnavailable
	}
	if options.Recovery && !options.Active {
		return nil, diagnostics.ErrInvalid
	}
	providers := make(map[string]NativeProvider, len(deps.Providers))
	for kind, provider := range deps.Providers {
		if (kind != "tool_binding" && kind != "google_account" && kind != "slack_account") || provider.State == nil || provider.MaxRefreshDispatches < 0 || provider.MaxRefreshDispatches > 2 || (provider.Refresh != nil && (provider.VerifyRefresh == nil || provider.MaxRefreshDispatches == 0)) {
			return nil, diagnostics.ErrInvalid
		}
		providers[kind] = provider
	}
	deps.Providers = providers
	r := &Runtime{deps: deps, options: options, owners: map[string]admissionWindow{}}
	registry := diagnostics.NewCheckRegistry()
	if err := r.register(registry); err != nil {
		return nil, err
	}
	plans, err := diagnostics.NewPlanService(control, deps.Cipher, registry, r.authorize, diagnostics.PlanOptions{Active: options.Active, Recovery: options.Recovery, ExecutionTimeout: options.ExecutionTimeout, TTL: options.TTL, Clock: options.Clock, ObserveCheckOutcome: deps.ObserveCheckOutcome})
	if err != nil {
		return nil, err
	}
	r.plans = plans
	return r, nil
}

func (r *Runtime) now() time.Time {
	if r.options.Clock != nil {
		return r.options.Clock().UTC()
	}
	return time.Now().UTC()
}

// ActionsEnabled reports whether a new plan or native execution can be admitted.
// Local status and cancellation retain their independent current-authority gate.
func (r *Runtime) ActionsEnabled() bool { return r != nil && r.options.Active && !r.closed.Load() }
func (r *Runtime) scope(ctx context.Context, scope diagnostics.Scope) error {
	if r == nil || r.closed.Load() {
		return diagnostics.ErrDisabled
	}
	if !scope.Valid() || scope.Generation == 0 || ctx.Err() != nil {
		return diagnostics.ErrNotFound
	}
	if err := diagnostics.CheckAuthority(ctx); err != nil {
		return diagnostics.ErrNotFound
	}
	if err := r.deps.AuthorizeScope(ctx, scope); err != nil {
		return diagnostics.ErrNotFound
	}
	epoch, err := r.deps.Repository.Epoch(ctx, scope)
	if err != nil || epoch != scope.Generation {
		return diagnostics.ErrNotFound
	}
	return nil
}

func (r *Runtime) authorize(ctx context.Context, scope diagnostics.Scope, plan diagnostics.Plan, def diagnostics.CheckDefinition) error {
	if !r.options.Active {
		return diagnostics.ErrDisabled
	}
	if err := r.scope(ctx, scope); err != nil {
		return err
	}
	if def.External {
		for i := range plan.Steps {
			target := parseReference(plan.Steps[i].ResourceRef)
			if target.ResourceKind == "mcp_connection" && !r.mcpCostKnown(ctx, scope, target.ResourceRef) {
				return diagnostics.ErrUnavailable
			}
		}
	}
	if !def.Repair && !def.External && def.MaxDispatches == 0 {
		return nil
	}
	approval, ok := ctx.Value(consentKey{}).(consent)
	if !ok || approval.id != plan.ID || approval.hash != plan.Hash || approval.scope != scope {
		return diagnostics.ErrAuthorization
	}
	return nil
}

func (r *Runtime) admit(scope diagnostics.Scope) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	for owner, window := range r.owners {
		if now.Sub(window.start) >= time.Minute {
			delete(r.owners, owner)
		}
	}
	if now.Sub(r.process.start) >= time.Minute {
		r.process = admissionWindow{start: now}
	}
	owner := r.owners[scope.OwnerID]
	if owner.start.IsZero() {
		owner.start = now
	}
	if owner.count >= 5 || r.process.count >= 20 || len(r.owners) >= 500 && owner.count == 0 {
		return diagnostics.ErrCapacity
	}
	owner.count++
	r.process.count++
	r.owners[scope.OwnerID] = owner
	return nil
}

// Propose resolves the exact target and selects bounded checks on the server.
func (r *Runtime) Propose(ctx context.Context, scope diagnostics.Scope, request Request) (diagnostics.Plan, error) {
	if r == nil || !r.options.Active {
		return diagnostics.Plan{}, diagnostics.ErrDisabled
	}
	if err := r.scope(ctx, scope); err != nil {
		return diagnostics.Plan{}, err
	}
	if request.Intent != "inspect" && request.Intent != "verify" {
		return diagnostics.Plan{}, diagnostics.ErrInvalid
	}
	data, err := json.Marshal(struct {
		Target Target
		Intent string
	}{request.Target, request.Intent})
	if err != nil {
		return diagnostics.Plan{}, diagnostics.ErrInvalid
	}
	digest := sha256.Sum256(data)
	requestDigest := hex.EncodeToString(digest[:])
	id, err := diagnostics.PlanIDForKey(scope, request.IdempotencyKey)
	if err != nil {
		return diagnostics.Plan{}, err
	}
	if existing, readErr := r.plans.Get(ctx, scope, id); readErr == nil {
		if existing.RequestDigest != requestDigest {
			return diagnostics.Plan{}, diagnostics.ErrPlanConflict
		}
		return r.Get(ctx, scope, existing.ID)
	} else if !errors.Is(readErr, diagnostics.ErrNotFound) {
		return diagnostics.Plan{}, readErr
	}
	target, root, err := r.resolve(ctx, scope, request.Target)
	if err != nil {
		return diagnostics.Plan{}, err
	}
	steps, err := r.selectSteps(ctx, scope, target, request.Intent)
	if err != nil {
		return diagnostics.Plan{}, err
	}
	if admissionErr := r.admit(scope); admissionErr != nil {
		return diagnostics.Plan{}, admissionErr
	}
	return r.plans.ProposeWithKey(ctx, scope, root, steps, 0, request.IdempotencyKey, requestDigest)
}

// Get returns existing current-scope state without admitting another execution.
func (r *Runtime) Get(ctx context.Context, scope diagnostics.Scope, id string) (diagnostics.Plan, error) {
	if err := r.scope(ctx, scope); err != nil {
		return diagnostics.Plan{}, err
	}
	plan, err := r.plans.Get(ctx, scope, id)
	if err != nil {
		return diagnostics.Plan{}, err
	}
	for i := range plan.Steps {
		if _, readErr := r.revision(ctx, scope, plan.Steps[i].ResourceRef); readErr != nil {
			return diagnostics.Plan{}, diagnostics.ErrNotFound
		}
	}
	return plan, nil
}

// Execute binds an explicit authenticated confirmation to the exact existing
// plan. Repeats return the existing run before consuming rate or action budget.
func (r *Runtime) Execute(ctx context.Context, scope diagnostics.Scope, id, hash string, revision uint64, key string) (diagnostics.Plan, error) {
	if r == nil || !r.options.Active {
		return diagnostics.Plan{}, diagnostics.ErrDisabled
	}
	if err := r.scope(ctx, scope); err != nil {
		return diagnostics.Plan{}, err
	}
	clientKey, err := uuid.Parse(key)
	if err != nil || clientKey == uuid.Nil || clientKey.String() != key {
		return diagnostics.Plan{}, diagnostics.ErrInvalid
	}
	plan, err := r.Get(ctx, scope, id)
	if err != nil {
		return diagnostics.Plan{}, err
	}
	if plan.Hash != hash {
		return diagnostics.Plan{}, diagnostics.ErrPlanConflict
	}
	if plan.RunID != "" || plan.State == diagnostics.PlanCancelled || plan.State == diagnostics.PlanFailed || plan.State == diagnostics.PlanCompleted || plan.State == diagnostics.PlanExpired || plan.State == diagnostics.PlanStale {
		return plan, nil
	}
	if plan.Revision != revision {
		return diagnostics.Plan{}, diagnostics.ErrPlanConflict
	}
	if !plan.ExpiresAt.After(r.now()) {
		return diagnostics.Plan{}, diagnostics.ErrStalePlan
	}
	if admissionErr := r.admit(scope); admissionErr != nil {
		return diagnostics.Plan{}, admissionErr
	}
	ctx = context.WithValue(ctx, consentKey{}, consent{id: plan.ID, hash: plan.Hash, scope: scope})
	if _, err = r.plans.Authorize(ctx, scope, id); err != nil {
		return diagnostics.Plan{}, err
	}
	return r.plans.Execute(ctx, scope, id)
}

// Cancel prevents all future sends and never interprets cancellation as a
// verified remote stop or permission to create a replacement run.
func (r *Runtime) Cancel(ctx context.Context, scope diagnostics.Scope, id string) (diagnostics.Plan, error) {
	if err := r.scope(ctx, scope); err != nil {
		return diagnostics.Plan{}, err
	}
	if _, err := r.Get(ctx, scope, id); err != nil {
		return diagnostics.Plan{}, err
	}
	return r.plans.Cancel(ctx, scope, id)
}

// Close stops new runs and cancels every in-process native executor. Unknown
// outcomes remain durable and are never resumed automatically after restart.
func (r *Runtime) Close() {
	if r != nil {
		r.closed.Store(true)
		r.plans.Close()
	}
}
