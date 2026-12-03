package diagnostics

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

// ErrAuthorization signals that current hash-bound consent or authority is missing.
var ErrAuthorization = errors.New("diagnostic authorization required")

// ErrStalePlan signals that the plan expired or its native binding changed.
var ErrStalePlan = errors.New("diagnostic plan stale")

// ErrPlanConflict reports reuse of an idempotency key for a different request.
var ErrPlanConflict = errors.New("diagnostic plan conflict")

// PlanState describes the durable lifecycle of a diagnostic plan.
type PlanState string

// PlanAwaiting and related values describe plan execution and terminal states.
const (
	PlanAwaiting    PlanState = "awaiting_authorization"
	PlanReady       PlanState = "ready"
	PlanRunning     PlanState = "running"
	PlanCompleted   PlanState = "completed"
	PlanPartial     PlanState = "partial"
	PlanFailed      PlanState = "failed"
	PlanCancelled   PlanState = "cancelled"
	PlanInterrupted PlanState = "interrupted"
	PlanExpired     PlanState = "expired"
	PlanStale       PlanState = "stale"
)

// StepState distinguishes reservation, observation and verification of one plan step.
type StepState string

// StepNotStarted and related values preserve step dispatch and outcome uncertainty.
const (
	StepNotStarted StepState = "not_started"
	StepReserved   StepState = "dispatch_reserved"
	StepObserved   StepState = "observed"
	StepVerified   StepState = "verified"
	StepFailed     StepState = "failed"
	StepUnknown    StepState = "unknown"
)

// PlanStep binds a registered definition and resource revision to its recorded outcome.
type PlanStep struct {
	ID                 string    `json:"id"`
	DefinitionID       string    `json:"definition_id"`
	DefinitionRevision string    `json:"definition_revision"`
	ResourceRef        string    `json:"resource_ref,omitempty"`
	ResourceRevision   string    `json:"resource_revision"`
	Repair             bool      `json:"repair"`
	External           bool      `json:"external,omitempty"`
	MaxDispatches      int       `json:"max_dispatches,omitempty"`
	CostKnown          bool      `json:"cost_known,omitempty"`
	State              StepState `json:"state"`
	Result             *Result   `json:"result,omitempty"`
	Dispatches         int       `json:"dispatches"`
	ReservedCostMicros int64     `json:"reserved_cost_micros"`
}

// Plan is the encrypted, scope-bound control state for a bounded diagnostic run.
type Plan struct {
	Version                int        `json:"version"`
	ID                     string     `json:"id"`
	Scope                  Scope      `json:"scope"`
	RootID                 string     `json:"root_id"`
	Hash                   string     `json:"hash"`
	RequestDigest          string     `json:"request_digest,omitempty"`
	Revision               uint64     `json:"revision"`
	RunID                  string     `json:"run_id,omitempty"`
	ProcessID              string     `json:"process_id,omitempty"`
	State                  PlanState  `json:"state"`
	CreatedAt              time.Time  `json:"created_at"`
	ExpiresAt              time.Time  `json:"expires_at"`
	StartedAt              time.Time  `json:"started_at,omitempty"`
	FinishedAt             time.Time  `json:"finished_at,omitempty"`
	AdditionalBudgetMicros int64      `json:"additional_budget_micros"`
	ReservedCostMicros     int64      `json:"reserved_cost_micros"`
	Dispatches             int        `json:"dispatches"`
	Steps                  []PlanStep `json:"steps"`
}

// StepRequest selects a reviewed check and an opaque authorized resource.
type StepRequest struct {
	DefinitionID string
	ResourceRef  string
}

// CheckDefinition can only be installed by reviewed host code. Run must use
// the original executor/authority boundary and call ReserveDispatch before
// EVERY upstream send, including retries, refresh and continuation requests.
// No external descriptor or model text is accepted as an executable callback.
type CheckDefinition struct {
	ID                string
	Revision          string
	Family            Family
	Repair            bool
	External          bool
	ExternalChecks    int
	MaxDispatches     int
	CostKnown         bool
	MaxCostMicros     int64
	VerificationScope VerificationScope
	VerifierRef       string
	ResourceRevision  func(context.Context, Scope, string) (string, error)
	Run               func(context.Context, Scope, string, *DispatchBudget) (Result, error)
	Verify            func(context.Context, Scope, string, *DispatchBudget, Result) (Result, error)
}

// CheckRegistry stores immutable definitions installed by reviewed host code.
type CheckRegistry struct {
	mu          sync.RWMutex
	definitions map[string]CheckDefinition
}

// NewCheckRegistry creates an empty registry with no executable checks or repairs.
func NewCheckRegistry() *CheckRegistry {
	return &CheckRegistry{definitions: map[string]CheckDefinition{}}
}

// Register adds one reviewed definition and rejects duplicate or unsafe contracts.
func (r *CheckRegistry) Register(def CheckDefinition) error {
	if r == nil || !codePattern.MatchString(def.ID) || !codePattern.MatchString(def.Revision) || !families[def.Family] || def.Run == nil || def.ResourceRevision == nil || def.MaxDispatches < 0 || def.MaxDispatches > 6 || def.ExternalChecks < 0 || def.ExternalChecks > 2 || !def.CostKnown || def.MaxCostMicros < 0 || !validVerificationScope(def.VerificationScope) || !codePattern.MatchString(def.VerifierRef) {
		return ErrInvalid
	}
	if def.Repair {
		if def.Verify == nil {
			return ErrInvalid
		}
		switch def.ID {
		case "oauth_refresh", "connection_reconnect", "retry_safe_read", "reconcile_operation":
		default:
			return ErrInvalid
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.definitions[def.ID]; exists {
		return ErrInvalid
	}
	r.definitions[def.ID] = def
	return nil
}
func (r *CheckRegistry) definition(id string) (CheckDefinition, bool) {
	if r == nil {
		return CheckDefinition{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.definitions[id]
	return d, ok
}

// PlanAuthorizer checks CURRENT authority and exact hash-bound consent. It must
// not perform external requests or prompts; absence of consent returns
// ErrAuthorization. Native executors still enforce their own stronger policy.
type PlanAuthorizer func(context.Context, Scope, Plan, CheckDefinition) error

// PlanOptions sets explicit capability flags and bounded plan lifetimes.
type PlanOptions struct {
	ObserveCheckOutcome func(CheckOutcome)
	Active              bool
	Recovery            bool
	ExecutionTimeout    time.Duration
	TTL                 time.Duration
	Clock               func() time.Time
}

// PlanService coordinates durable claims, authority checks and bounded check execution.
type PlanService struct {
	closed    atomic.Bool
	repo      ControlRepository
	cipher    Cipher
	registry  *CheckRegistry
	authorize PlanAuthorizer
	options   PlanOptions
	processID string
	mu        sync.Mutex
	owners    map[string]bool
	running   int
	cancels   map[string]context.CancelFunc
}

// NewPlanService constructs a fail-closed executor backed by encrypted control state.
func NewPlanService(repo ControlRepository, cipher Cipher, registry *CheckRegistry, authorize PlanAuthorizer, options PlanOptions) (*PlanService, error) {
	if repo == nil || cipher == nil || registry == nil || authorize == nil {
		return nil, ErrUnavailable
	}
	if options.Recovery && !options.Active {
		return nil, ErrInvalid
	}
	if options.TTL == 0 {
		options.TTL = 10 * time.Minute
	}
	if options.ExecutionTimeout == 0 {
		options.ExecutionTimeout = 120 * time.Second
	}
	if options.TTL < time.Second || options.TTL > 10*time.Minute || options.ExecutionTimeout < time.Millisecond || options.ExecutionTimeout > 120*time.Second {
		return nil, ErrInvalid
	}
	return &PlanService{repo: repo, cipher: cipher, registry: registry, authorize: authorize, options: options, processID: uuid.NewString(), owners: map[string]bool{}, cancels: map[string]context.CancelFunc{}}, nil
}
func (p *PlanService) now() time.Time {
	if p.options.Clock != nil {
		return p.options.Clock().UTC()
	}
	return time.Now().UTC()
}
func (p *PlanService) enabled() bool { return p != nil && p.options.Active && !p.closed.Load() }

// Close prevents new claims/reservations and cancels all in-process native runs.
// Durable unresolved fences remain intact for restart reconciliation.
func (p *PlanService) Close() {
	if p == nil {
		return
	}
	p.closed.Store(true)
	p.mu.Lock()
	for _, cancel := range p.cancels {
		cancel()
	}
	p.mu.Unlock()
}

// Propose persists a bounded, hash-bound plan without executing its checks.
func (p *PlanService) Propose(ctx context.Context, scope Scope, rootID string, requests []StepRequest, budgetMicros int64) (Plan, error) {
	return p.propose(ctx, scope, rootID, requests, budgetMicros, uuid.NewString(), "")
}

// ProposeWithKey returns the same server plan for the same opaque client UUID.
// UUID derivation is a lookup identity over opaque IDs, not anonymization of
// labels, endpoints, commands or other low-entropy private values. The encrypted
// request digest prevents the key from changing its authorized target or intent.
func (p *PlanService) ProposeWithKey(ctx context.Context, scope Scope, rootID string, requests []StepRequest, budgetMicros int64, key, digest string) (Plan, error) {
	if !p.enabled() {
		return Plan{}, ErrDisabled
	}
	id, err := PlanIDForKey(scope, key)
	if err != nil || len(digest) != 64 {
		return Plan{}, ErrInvalid
	}
	if _, err = hex.DecodeString(digest); err != nil {
		return Plan{}, ErrInvalid
	}
	if existing, readErr := p.read(ctx, scope, id); readErr == nil {
		if existing.RequestDigest != digest {
			return Plan{}, ErrPlanConflict
		}
		return p.Get(ctx, scope, id)
	} else if !errors.Is(readErr, ErrNotFound) {
		return Plan{}, readErr
	}
	plan, err := p.propose(ctx, scope, rootID, requests, budgetMicros, id, digest)
	if err != nil {
		// Concurrent creates and a lost commit response retain the same plan ID.
		if existing, readErr := p.read(ctx, scope, id); readErr == nil {
			if existing.RequestDigest != digest {
				return Plan{}, ErrPlanConflict
			}
			return p.Get(ctx, scope, id)
		}
	}
	return plan, err
}

// PlanIDForKey computes a stable lookup ID from opaque scope and client UUIDs.
func PlanIDForKey(scope Scope, key string) (string, error) {
	clientKey, err := uuid.Parse(key)
	if err != nil || clientKey == uuid.Nil || clientKey.String() != key || !scope.Valid() {
		return "", ErrInvalid
	}
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(scope.OwnerID+"\x00"+scope.CallerID+"\x00"+scope.ConversationID+"\x00"+string(scope.Domain)+"\x00"+key)).String(), nil
}

func (p *PlanService) propose(ctx context.Context, scope Scope, rootID string, requests []StepRequest, budgetMicros int64, id, digest string) (Plan, error) {
	if !p.enabled() {
		return Plan{}, ErrDisabled
	}
	if err := p.admitStorage(ctx); err != nil {
		return Plan{}, err
	}
	if !scope.Valid() || scope.Generation == 0 || !opaqueID(rootID) || len(requests) == 0 || len(requests) > 5 || budgetMicros < 0 {
		return Plan{}, ErrInvalid
	}
	now := p.now()
	plan := Plan{Version: 1, ID: id, Scope: scope, RootID: rootID, RequestDigest: digest, Revision: 1, State: PlanReady, CreatedAt: now, ExpiresAt: now.Add(p.options.TTL), AdditionalBudgetMicros: budgetMicros}
	maxDispatches, externalChecks, cost := 0, 0, int64(0)
	for _, request := range requests {
		def, ok := p.registry.definition(request.DefinitionID)
		if !ok || def.Repair && !p.options.Recovery || request.ResourceRef != "" && (!opaqueID(request.ResourceRef) || len(request.ResourceRef) > 128) {
			return Plan{}, ErrInvalid
		}
		revision, err := def.ResourceRevision(ctx, scope, request.ResourceRef)
		if err != nil || !opaqueID(revision) {
			return Plan{}, ErrStalePlan
		}
		maxDispatches += def.MaxDispatches
		if def.ExternalChecks > 0 {
			externalChecks += def.ExternalChecks
		} else if def.External || def.MaxDispatches > 0 {
			externalChecks++
		}
		if def.MaxCostMicros > budgetMicros-cost {
			return Plan{}, ErrCapacity
		}
		cost += def.MaxCostMicros
		plan.Steps = append(plan.Steps, PlanStep{ID: uuid.NewString(), DefinitionID: def.ID, DefinitionRevision: def.Revision, ResourceRef: request.ResourceRef, ResourceRevision: revision, Repair: def.Repair, External: def.External, MaxDispatches: def.MaxDispatches, CostKnown: def.CostKnown, State: StepNotStarted})
	}
	if maxDispatches > 6 || externalChecks > 2 {
		return Plan{}, ErrCapacity
	}
	plan.Hash = planHash(plan)
	if plan.Hash == "" {
		return Plan{}, ErrInvalid
	}
	for i := range plan.Steps {
		step := &plan.Steps[i]
		def, _ := p.registry.definition(step.DefinitionID)
		if err := p.authorize(ctx, scope, plan, def); err != nil {
			if !errors.Is(err, ErrAuthorization) {
				return Plan{}, err
			}
			plan.State = PlanAwaiting
		}
	}
	record, err := p.encode(plan)
	if err != nil {
		return Plan{}, err
	}
	if err := p.repo.CreateControl(ctx, record); err != nil {
		return Plan{}, err
	}
	return plan, nil
}

func planHash(plan Plan) string {
	type immutableStep struct {
		ID, DefinitionID, DefinitionRevision, ResourceRef, ResourceRevision string
		Repair                                                              bool
		External                                                            bool `json:"External,omitempty"`
		MaxDispatches                                                       int  `json:"MaxDispatches,omitempty"`
		CostKnown                                                           bool `json:"CostKnown,omitempty"`
	}
	steps := make([]immutableStep, 0, len(plan.Steps))
	for i := range plan.Steps {
		s := &plan.Steps[i]
		steps = append(steps, immutableStep{s.ID, s.DefinitionID, s.DefinitionRevision, s.ResourceRef, s.ResourceRevision, s.Repair, s.External, s.MaxDispatches, s.CostKnown})
	}
	data, err := json.Marshal(struct {
		ID                   string
		RequestDigest        string `json:"RequestDigest,omitempty"`
		Scope                Scope
		RootID               string
		CreatedAt, ExpiresAt time.Time
		Budget               int64
		Steps                []immutableStep
	}{plan.ID, plan.RequestDigest, plan.Scope, plan.RootID, plan.CreatedAt, plan.ExpiresAt, plan.AdditionalBudgetMicros, steps})
	if err != nil {
		return ""
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func (p *PlanService) encode(plan Plan) (ControlRecord, error) {
	data, err := json.Marshal(plan)
	if err != nil || len(data) > MaxRecordBytes {
		return ControlRecord{}, ErrCapacity
	}
	encrypted, err := p.cipher.Encrypt(string(data))
	if err != nil {
		return ControlRecord{}, ErrUnavailable
	}
	return ControlRecord{ID: plan.ID, Scope: plan.Scope, Revision: plan.Revision, RunID: plan.RunID, CreatedAt: plan.CreatedAt, ExpiresAt: plan.ExpiresAt, Terminal: controlTerminal(plan), Ciphertext: encrypted, ReservedBytes: 16 << 10}, nil
}
func (p *PlanService) read(ctx context.Context, scope Scope, id string) (Plan, error) {
	if p == nil || p.repo == nil || p.cipher == nil {
		return Plan{}, ErrUnavailable
	}
	if !scope.Valid() || !opaqueID(id) {
		return Plan{}, ErrNotFound
	}
	record, err := p.repo.GetControl(ctx, scope, id)
	if err != nil {
		return Plan{}, err
	}
	if record.ID != id || record.Scope != scope {
		return Plan{}, ErrNotFound
	}
	plain, err := p.cipher.Decrypt(record.Ciphertext)
	if err != nil || len(plain) > MaxRecordBytes {
		return Plan{}, ErrUnavailable
	}
	var plan Plan
	decoder := json.NewDecoder(strings.NewReader(plain))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&plan) != nil || decoder.Decode(new(any)) != io.EOF || plan.Version != 1 || plan.ID != record.ID || plan.Scope != scope || plan.Revision != record.Revision || plan.RunID != record.RunID || !plan.CreatedAt.Equal(record.CreatedAt) || !plan.ExpiresAt.Equal(record.ExpiresAt) || plan.Hash != planHash(plan) || controlTerminal(plan) != record.Terminal || !validPlan(plan) {
		return Plan{}, ErrUnavailable
	}
	return plan, nil
}

// Get returns authorized plan state and marks an older process run interrupted in the view.
func (p *PlanService) Get(ctx context.Context, scope Scope, id string) (Plan, error) {
	plan, err := p.read(ctx, scope, id)
	if err != nil {
		return Plan{}, err
	}
	if plan.State == PlanRunning && plan.ProcessID != p.processID {
		plan.State = PlanInterrupted
		for i := range plan.Steps {
			if plan.Steps[i].State == StepReserved {
				plan.Steps[i].State = StepUnknown
			}
		}
	}
	return plan, nil
}

func (p *PlanService) save(ctx context.Context, old, next Plan) (bool, error) {
	next.Revision = old.Revision + 1
	record, err := p.encode(next)
	if err != nil {
		return false, err
	}
	return p.repo.CompareAndSwapControl(ctx, old.Scope, old.ID, old.Revision, record)
}

func (p *PlanService) check(ctx context.Context, plan Plan, step PlanStep) (CheckDefinition, error) {
	if !p.enabled() {
		return CheckDefinition{}, ErrDisabled
	}
	if err := p.admitStorage(ctx); err != nil {
		return CheckDefinition{}, err
	}
	if ctx.Err() != nil {
		return CheckDefinition{}, ctx.Err()
	}
	if !plan.ExpiresAt.After(p.now()) {
		return CheckDefinition{}, ErrStalePlan
	}
	def, ok := p.registry.definition(step.DefinitionID)
	if !ok || def.Revision != step.DefinitionRevision || def.Repair != step.Repair || def.Repair && !p.options.Recovery {
		return CheckDefinition{}, ErrStalePlan
	}
	revision, err := def.ResourceRevision(ctx, plan.Scope, step.ResourceRef)
	if err != nil || revision != step.ResourceRevision {
		return CheckDefinition{}, ErrStalePlan
	}
	if err := p.authorize(ctx, plan.Scope, plan, def); err != nil {
		return CheckDefinition{}, err
	}
	return def, nil
}

// Authorize rechecks current hash-bound authority before making a waiting plan ready.
func (p *PlanService) Authorize(ctx context.Context, scope Scope, id string) (Plan, error) {
	if !p.enabled() {
		return Plan{}, ErrDisabled
	}
	plan, err := p.read(ctx, scope, id)
	if err != nil {
		return Plan{}, err
	}
	if plan.State != PlanAwaiting {
		return plan, nil
	}
	for i := range plan.Steps {
		step := &plan.Steps[i]
		if _, err = p.check(ctx, plan, *step); err != nil {
			return Plan{}, err
		}
	}
	next := plan
	next.State = PlanReady
	ok, err := p.save(ctx, plan, next)
	if err != nil {
		return Plan{}, err
	}
	if !ok {
		return p.Get(ctx, scope, id)
	}
	return p.Get(ctx, scope, id)
}

// Cancel closes a plan to new dispatches and signals its current executor.
func (p *PlanService) Cancel(ctx context.Context, scope Scope, id string) (Plan, error) {
	for attempt := 0; attempt < 4; attempt++ {
		plan, err := p.read(ctx, scope, id)
		if err != nil {
			return Plan{}, err
		}
		if terminalPlan(plan.State) {
			return plan, nil
		}
		next := plan
		next.State = PlanCancelled
		next.FinishedAt = p.now()
		for i := range next.Steps {
			if next.Steps[i].State == StepReserved {
				next.Steps[i].State = StepFailed
				if next.Steps[i].Dispatches > 0 {
					next.Steps[i].State = StepUnknown
				}
			}
		}
		ok, err := p.save(ctx, plan, next)
		if err != nil {
			return Plan{}, err
		}
		if ok {
			p.mu.Lock()
			cancel := p.cancels[id]
			p.mu.Unlock()
			if cancel != nil {
				cancel()
			}
			return p.Get(ctx, scope, id)
		}
	}
	return Plan{}, ErrCapacity
}

func terminalPlan(state PlanState) bool {
	switch state {
	case PlanCompleted, PlanPartial, PlanFailed, PlanCancelled, PlanInterrupted, PlanExpired, PlanStale:
		return true
	}
	return false
}

func controlTerminal(plan Plan) bool {
	if !terminalPlan(plan.State) {
		return false
	}
	for i := range plan.Steps {
		step := &plan.Steps[i]
		if step.State == StepReserved || step.State == StepUnknown || step.Dispatches > 0 && step.Result != nil && step.Result.EffectState == EffectStateUnknown {
			return false
		}
	}
	return true
}
func validPlan(plan Plan) bool {
	if !plan.Scope.Valid() || !opaqueID(plan.ID) || !opaqueID(plan.RootID) || plan.Revision == 0 || plan.CreatedAt.IsZero() || !plan.ExpiresAt.After(plan.CreatedAt) || plan.ExpiresAt.Sub(plan.CreatedAt) > 10*time.Minute || len(plan.Steps) == 0 || len(plan.Steps) > 5 || plan.AdditionalBudgetMicros < 0 || plan.ReservedCostMicros < 0 || plan.ReservedCostMicros > plan.AdditionalBudgetMicros || plan.Dispatches < 0 || plan.Dispatches > 6 {
		return false
	}
	switch plan.State {
	case PlanAwaiting, PlanReady, PlanRunning, PlanCompleted, PlanPartial, PlanFailed, PlanCancelled, PlanInterrupted, PlanExpired, PlanStale:
	default:
		return false
	}
	if plan.RunID != "" && (!opaqueID(plan.RunID) || !opaqueID(plan.ProcessID)) {
		return false
	}
	ids := map[string]bool{}
	sends, cost := 0, int64(0)
	for i := range plan.Steps {
		step := &plan.Steps[i]
		if !opaqueID(step.ID) || ids[step.ID] || !codePattern.MatchString(step.DefinitionID) || !codePattern.MatchString(step.DefinitionRevision) || !opaqueID(step.ResourceRevision) || step.ResourceRef != "" && !opaqueID(step.ResourceRef) || step.MaxDispatches < 0 || step.MaxDispatches > 6 || step.Dispatches < 0 || step.Dispatches > 6 || step.ReservedCostMicros < 0 || step.ReservedCostMicros > plan.AdditionalBudgetMicros-cost {
			return false
		}
		ids[step.ID] = true
		sends += step.Dispatches
		cost += step.ReservedCostMicros
		switch step.State {
		case StepNotStarted, StepReserved, StepObserved, StepVerified, StepFailed, StepUnknown:
		default:
			return false
		}
		if step.Result != nil && step.Result.Validate() != nil {
			return false
		}
	}
	return sends == plan.Dispatches && cost == plan.ReservedCostMicros
}

// Execute is synchronous and bounded. Duplicate calls return the existing run;
// a host may expose asynchronous delivery without changing the durable claim.
func (p *PlanService) Execute(ctx context.Context, scope Scope, id string) (Plan, error) {
	if !p.enabled() {
		return Plan{}, ErrDisabled
	}
	plan, err := p.read(ctx, scope, id)
	if err != nil {
		return Plan{}, err
	}
	if plan.State == PlanRunning || terminalPlan(plan.State) {
		return p.getAfterRun(ctx, scope, id)
	}
	if plan.State != PlanReady {
		return plan, ErrAuthorization
	}
	p.mu.Lock()
	if p.running >= 2 || p.owners[scope.OwnerID] {
		p.mu.Unlock()
		current, readErr := p.getAfterRun(ctx, scope, id)
		if readErr == nil && (current.State == PlanRunning || terminalPlan(current.State)) {
			return current, nil
		}
		return Plan{}, ErrCapacity
	}
	p.running++
	p.owners[scope.OwnerID] = true
	p.mu.Unlock()
	defer func() { p.mu.Lock(); p.running--; delete(p.owners, scope.OwnerID); p.mu.Unlock() }()
	for i := range plan.Steps {
		step := &plan.Steps[i]
		if _, err = p.check(ctx, plan, *step); err != nil {
			if errors.Is(err, ErrStalePlan) || errors.Is(err, ErrAuthorization) {
				next := plan
				next.State = PlanStale
				if !plan.ExpiresAt.After(p.now()) {
					next.State = PlanExpired
				}
				next.FinishedAt = p.now()
				if _, saveErr := p.save(ctx, plan, next); saveErr != nil {
					return Plan{}, saveErr
				}
			}
			return plan, err
		}
	}
	next := plan
	next.State = PlanRunning
	next.RunID = uuid.NewString()
	next.ProcessID = p.processID
	next.StartedAt = p.now()
	ok, err := p.save(ctx, plan, next)
	if err != nil {
		return Plan{}, err
	}
	if !ok {
		return p.getAfterRun(ctx, scope, id)
	}
	deadline := next.StartedAt.Add(p.options.ExecutionTimeout)
	if next.ExpiresAt.Before(deadline) {
		deadline = next.ExpiresAt
	}
	runCtx, cancel := context.WithDeadline(ctx, deadline)
	p.mu.Lock()
	p.cancels[id] = cancel
	p.mu.Unlock()
	defer func() { cancel(); p.mu.Lock(); delete(p.cancels, id); p.mu.Unlock() }()
	for index := range next.Steps {
		current, readErr := p.read(runCtx, scope, id)
		if readErr != nil {
			return Plan{}, readErr
		}
		if current.State != PlanRunning || current.RunID != next.RunID {
			return p.getAfterRun(ctx, scope, id)
		}
		step := current.Steps[index]
		def, checkErr := p.check(runCtx, current, step)
		if checkErr != nil {
			return p.finish(ctx, current, PlanInterrupted, index, DefaultResult(checkErr))
		}
		if step.State != StepNotStarted {
			return p.finish(ctx, current, PlanInterrupted, index, DefaultResult(nil))
		}
		reserved := current
		reserved.Steps = append([]PlanStep(nil), current.Steps...)
		reserved.Steps[index].State = StepReserved
		ok, err = p.save(runCtx, current, reserved)
		if err != nil {
			return Plan{}, err
		}
		if !ok {
			return p.getAfterRun(ctx, scope, id)
		}
		budget := &DispatchBudget{service: p, scope: scope, planID: id, runID: next.RunID, stepIndex: index, definition: def, authorization: runCtx}
		result, runErr := def.Run(WithDispatchBudget(runCtx, budget), scope, step.ResourceRef, budget)
		result = Normalize(result)
		if runErr != nil && result.Outcome == OutcomeUnverified {
			result = DefaultResult(runErr)
		}
		if runCtx.Err() != nil {
			runErr = runCtx.Err()
		}
		verified := def.Repair && runErr == nil
		if verified {
			result, runErr = def.Verify(WithDispatchBudget(runCtx, budget), scope, step.ResourceRef, budget, result)
			result = Normalize(result)
		}
		p.observeCheck(def, result, runErr != nil, verified)
		current, readErr = p.readAfterRun(ctx, scope, id)
		if readErr != nil {
			return Plan{}, readErr
		}
		if current.State != PlanRunning {
			return p.getAfterRun(ctx, scope, id)
		}
		if runErr != nil || result.Outcome == OutcomeUnknown || result.EffectState == EffectStateUnknown {
			return p.finish(ctx, current, PlanInterrupted, index, result)
		}
		if result.Outcome != OutcomeSucceeded || result.Verification != VerificationVerified || result.VerificationScope != def.VerificationScope || result.VerifierRef != def.VerifierRef {
			return p.finish(ctx, current, PlanFailed, index, result)
		}
		completed := current
		completed.Steps = append([]PlanStep(nil), current.Steps...)
		completed.Steps[index].State = StepVerified
		minimal := controlResult(result)
		completed.Steps[index].Result = &minimal
		ok, err = p.save(context.WithoutCancel(ctx), current, completed)
		if err != nil {
			return Plan{}, err
		}
		if !ok {
			return p.getAfterRun(ctx, scope, id)
		}
	}
	current, err := p.readAfterRun(ctx, scope, id)
	if err != nil {
		return Plan{}, err
	}
	return p.finish(ctx, current, PlanCompleted, -1, Result{})
}

// readAfterRun finishes local bookkeeping after caller cancellation with a
// replacement deadline. Pool starvation must not hold execution slots forever.
func (p *PlanService) readAfterRun(ctx context.Context, scope Scope, id string) (Plan, error) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 100*time.Millisecond)
	defer cancel()
	return p.read(cleanup, scope, id)
}

// getAfterRun bounds fallback status reads after a claim or native callback,
// including concurrent cancellation and completion CAS conflicts.
func (p *PlanService) getAfterRun(ctx context.Context, scope Scope, id string) (Plan, error) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 100*time.Millisecond)
	defer cancel()
	return p.Get(cleanup, scope, id)
}

func controlResult(result Result) Result {
	r := OwnerProjection(result)
	r.CauseEvidence = nil
	r.NextActions = nil
	return r
}
func (p *PlanService) finish(ctx context.Context, plan Plan, state PlanState, index int, result Result) (Plan, error) {
	if plan.State != PlanRunning {
		return p.getAfterRun(ctx, plan.Scope, plan.ID)
	}
	next := plan
	// A reviewed callback cannot send without a durable reservation. A failed
	// local check or rejected pre-dispatch action must not consume an immortal
	// unknown-effect slot; canonical original-operation fences remain separate.
	if state == PlanInterrupted && index >= 0 && plan.Steps[index].Dispatches == 0 {
		state = PlanFailed
	}
	next.State = state
	next.FinishedAt = p.now()
	next.Steps = append([]PlanStep(nil), plan.Steps...)
	if index >= 0 {
		minimal := controlResult(result)
		next.Steps[index].Result = &minimal
		next.Steps[index].State = StepFailed
		if state == PlanInterrupted {
			next.Steps[index].State = StepUnknown
		}
	}
	cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 100*time.Millisecond)
	defer stop()
	ok, err := p.save(cleanup, plan, next)
	if err != nil {
		return Plan{}, err
	}
	if !ok {
		return p.Get(cleanup, plan.Scope, plan.ID)
	}
	return p.Get(cleanup, plan.Scope, plan.ID)
}

type budgetKey struct{}

// DispatchBudget persists each upstream send and estimated-cost reservation before dispatch.
type DispatchBudget struct {
	authorization context.Context
	service       *PlanService
	scope         Scope
	planID, runID string
	stepIndex     int
	definition    CheckDefinition
	mu            sync.Mutex
}

// Reservations returns the persisted send reservations for this exact run step.
// It describes admission, not successful delivery or an invoice measurement.
func (b *DispatchBudget) Reservations(ctx context.Context) (int, error) {
	if b == nil {
		return 0, ErrInvalid
	}
	plan, err := b.service.read(ctx, b.scope, b.planID)
	if err != nil {
		return 0, err
	}
	if plan.RunID != b.runID || b.stepIndex >= len(plan.Steps) {
		return 0, ErrStalePlan
	}
	return plan.Steps[b.stepIndex].Dispatches, nil
}

// WithDispatchBudget attaches the current plan step admission boundary.
func WithDispatchBudget(ctx context.Context, b *DispatchBudget) context.Context {
	return context.WithValue(ctx, budgetKey{}, b)
}

// DispatchBudgetFrom returns the host-bound budget for native transports.
func DispatchBudgetFrom(ctx context.Context) *DispatchBudget {
	budget, ok := ctx.Value(budgetKey{}).(*DispatchBudget)
	if !ok {
		return nil
	}
	return budget
}

// HasDispatchBudget reports whether native sends must use diagnostic admission.
func HasDispatchBudget(ctx context.Context) bool { return DispatchBudgetFrom(ctx) != nil }

// DispatchBudgetID isolates diagnostic transport sessions from ordinary pools.
func DispatchBudgetID(ctx context.Context) string {
	budget := DispatchBudgetFrom(ctx)
	if budget == nil {
		return ""
	}
	return budget.planID + ":" + budget.definition.ID
}

// ReserveDispatch reserves an upstream send against the current durable plan budget.
func ReserveDispatch(ctx context.Context, costMicros int64) error {
	b, ok := ctx.Value(budgetKey{}).(*DispatchBudget)
	if !ok || b == nil {
		return ErrAuthorization
	}
	return b.Reserve(ctx, costMicros)
}

// Reserve commits the transitive send/cost reservation before an actual send.
// A rejected reservation must prevent that send in the native transport.
func (b *DispatchBudget) Reserve(ctx context.Context, costMicros int64) error {
	if b == nil || costMicros < 0 {
		return ErrInvalid
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	checkCtx := ctx
	if b.authorization != nil {
		checkCtx = b.authorization
		if checkCtx.Err() != nil {
			return checkCtx.Err()
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for attempt := 0; attempt < 4; attempt++ {
		plan, err := b.service.read(ctx, b.scope, b.planID)
		if err != nil {
			return err
		}
		if plan.State != PlanRunning || plan.RunID != b.runID || b.stepIndex >= len(plan.Steps) {
			return ErrStalePlan
		}
		if plan.StartedAt.IsZero() || !plan.StartedAt.Add(b.service.options.ExecutionTimeout).After(b.service.now()) {
			return ErrStalePlan
		}
		step := plan.Steps[b.stepIndex]
		if step.State != StepReserved {
			return ErrStalePlan
		}
		if _, err = b.service.check(checkCtx, plan, step); err != nil {
			return err
		}
		if plan.Dispatches >= 6 || step.Dispatches >= b.definition.MaxDispatches || costMicros > plan.AdditionalBudgetMicros-plan.ReservedCostMicros || costMicros > b.definition.MaxCostMicros-step.ReservedCostMicros {
			return ErrCapacity
		}
		next := plan
		next.Steps = append([]PlanStep(nil), plan.Steps...)
		next.Dispatches++
		next.Steps[b.stepIndex].Dispatches++
		next.Steps[b.stepIndex].ReservedCostMicros += costMicros
		next.ReservedCostMicros += costMicros
		ok, err := b.service.save(ctx, plan, next)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	return ErrCapacity
}
