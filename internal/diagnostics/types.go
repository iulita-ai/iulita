// Package diagnostics provides owner-scoped, bounded diagnostic observations.
// It never executes a skill or grants authority to an external action.
package diagnostics

import (
	"context"
	"errors"
	"time"
)

// SchemaVersion identifies the closed diagnostic observation contract.
const SchemaVersion = 1

// MaxRecordBytes bounds the complete serialized observation or control payload.
const MaxRecordBytes = 8 << 10

// MaxFacts limits the reviewed facts retained in one observation.
const MaxFacts = 16

// MaxEvidence limits the observations supporting a diagnostic cause.
const MaxEvidence = 3

// ErrNotFound and companion errors expose stable failure classes without private details.
var (
	ErrNotFound    = errors.New("diagnostic operation unavailable")
	ErrUnavailable = errors.New("diagnostics unavailable")
	ErrStaleScope  = errors.New("diagnostic scope changed")
	ErrCapacity    = errors.New("diagnostic capacity exceeded")
	ErrDisabled    = errors.New("diagnostics disabled")
	ErrInvalid     = errors.New("invalid diagnostic request")
)

// Domain separates personal, mobile and Secretary data authority.
type Domain string

// DomainPersonal and related values preserve distinct personal data domains.
const (
	DomainPersonal  Domain = "personal"
	DomainMobile    Domain = "mobile"
	DomainSecretary Domain = "secretary"
)

// Scope is constructed only from the host's authenticated execution context.
// Generation is captured at admission and rechecked by the writer transaction.
type Scope struct {
	OwnerID        string `json:"owner_id"`
	CallerID       string `json:"caller_id"`
	ConversationID string `json:"conversation_id"`
	ResourceID     string `json:"resource_id,omitempty"`
	Domain         Domain `json:"domain"`
	Generation     uint64 `json:"generation"`
	Private        bool   `json:"private"`
}

// Family identifies a reviewed class of tools without exposing arbitrary remote names.
type Family string

// FamilyLegacy and related values are the finite reviewed tool families.
const (
	FamilyLegacy     Family = "legacy"
	FamilyRequest    Family = "request"
	FamilyQueue      Family = "queue"
	FamilyLLM        Family = "llm"
	FamilySSH        Family = "ssh"
	FamilyHTTP       Family = "http"
	FamilyMCP        Family = "mcp"
	FamilyGoogle     Family = "google"
	FamilySlack      Family = "slack"
	FamilyCraft      Family = "craft"
	FamilyTasks      Family = "tasks"
	FamilyScheduler  Family = "scheduler"
	FamilyStorage    Family = "storage"
	FamilyWeather    Family = "weather"
	FamilyMedia      Family = "media"
	FamilyDelivery   Family = "delivery"
	FamilyLocal      Family = "local"
	FamilyAgent      Family = "agent"
	FamilySecretary  Family = "secretary"
	FamilyDiagnostic Family = "diagnostic"
)

// Lifecycle describes invocation progress independently of semantic success.
type Lifecycle string

// LifecycleAdmitted and related values track invocation progress without semantic inference.
const (
	LifecycleAdmitted    Lifecycle = "admitted"
	LifecycleAwaiting    Lifecycle = "awaiting_confirmation"
	LifecycleRunning     Lifecycle = "running"
	LifecycleReturned    Lifecycle = "returned"
	LifecycleFailed      Lifecycle = "failed"
	LifecycleCancelled   Lifecycle = "cancelled"
	LifecycleInterrupted Lifecycle = "interrupted"
)

// Outcome describes the declared operation result without inferring the parent goal.
type Outcome string

// OutcomePending and related values classify declared operation results.
const (
	OutcomePending    Outcome = "pending"
	OutcomeSucceeded  Outcome = "succeeded"
	OutcomeFailed     Outcome = "failed"
	OutcomePartial    Outcome = "partial"
	OutcomeBlocked    Outcome = "blocked"
	OutcomeCancelled  Outcome = "cancelled"
	OutcomeUnknown    Outcome = "unknown"
	OutcomeUnverified Outcome = "unverified"
)

// DispatchState records whether the native dispatch boundary was crossed.
type DispatchState string

// NotDispatched and related values preserve known and unknown dispatch boundaries.
const (
	NotDispatched   DispatchState = "not_dispatched"
	Dispatched      DispatchState = "dispatched"
	DispatchUnknown DispatchState = "unknown"
)

// EffectKind identifies the class of possible resource mutation; cost is separate.
type EffectKind string

// EffectNone and related values classify resource effects independently of billing.
const (
	EffectNone        EffectKind = "none"
	EffectLocalWrite  EffectKind = "local_write"
	EffectRemoteWrite EffectKind = "remote_write"
	EffectMixed       EffectKind = "mixed"
	EffectUnknown     EffectKind = "unknown"
)

// EffectState records confirmed, partial or unknown effects independently of response status.
type EffectState string

// EffectStateNone and related values preserve effect uncertainty.
const (
	EffectStateNone    EffectState = "none"
	EffectConfirmed    EffectState = "confirmed"
	EffectPartial      EffectState = "partial"
	EffectStateUnknown EffectState = "unknown"
)

// Verification reports the state of an explicitly declared postcondition check.
type Verification string

// VerificationNotApplicable and related values describe postcondition evidence.
const (
	VerificationNotApplicable Verification = "not_applicable"
	VerificationUnverified    Verification = "unverified"
	VerificationVerified      Verification = "verified"
	VerificationFailed        Verification = "failed"
)

// VerificationScope limits what a verified result is allowed to prove.
type VerificationScope string

// VerifyProtocolResponse and related values limit the meaning of successful verification.
const (
	VerifyProtocolResponse    VerificationScope = "protocol_response"
	VerifyProviderAck         VerificationScope = "provider_ack"
	VerifyResourceReadback    VerificationScope = "resource_readback"
	VerifyChannelDelivery     VerificationScope = "channel_delivery"
	VerifyAcceptancePredicate VerificationScope = "acceptance_predicate"
)

// Category is the finite classification of diagnostic failure observations.
type Category string

// CategoryValidation and related values classify reviewed failure causes.
const (
	CategoryValidation     Category = "validation"
	CategoryConfiguration  Category = "configuration"
	CategoryPolicy         Category = "policy"
	CategoryConfirmation   Category = "confirmation"
	CategoryAuthentication Category = "authentication"
	CategoryAuthorization  Category = "authorization"
	CategoryNetwork        Category = "network"
	CategoryProtocol       Category = "protocol"
	CategoryProvider       Category = "provider"
	CategoryRateLimit      Category = "rate_limit"
	CategoryAccountLimit   Category = "account_limit"
	CategoryLocalResource  Category = "local_resource"
	CategoryInternal       Category = "internal"
	CategoryCancellation   Category = "cancellation"
	CategoryUnknown        Category = "unknown"
)

// Cause records a reviewed failure code and stage without raw upstream text.
type Cause struct {
	Category       Category `json:"category"`
	Code           string   `json:"code"`
	Stage          string   `json:"stage,omitempty"`
	Hop            int      `json:"hop,omitempty"`
	RootCauseKnown bool     `json:"root_cause_known"`
}

// Visibility preserves the sharing boundary of retained evidence.
type Visibility string

// VisibilityOwner and related values preserve owner and private-original sharing boundaries.
const (
	VisibilityOwner   Visibility = "owner"
	VisibilityPrivate Visibility = "private_original"
)

// Fact has no free-text value. Codes are checked against the key's allowlist.
type Fact struct {
	Key        string     `json:"key"`
	Number     *int64     `json:"number,omitempty"`
	Bool       *bool      `json:"bool,omitempty"`
	Code       string     `json:"code,omitempty"`
	Visibility Visibility `json:"visibility"`
	Provenance string     `json:"provenance"`
}

// Evidence records provenance for a bounded, code-owned cause observation.
type Evidence struct {
	Ref        string     `json:"ref"`
	Category   Category   `json:"category"`
	Source     Family     `json:"source"`
	Revision   string     `json:"revision"`
	ObservedAt time.Time  `json:"observed_at"`
	Visibility Visibility `json:"visibility"`
	Provenance string     `json:"provenance"`
}

// NativeRef links to existing execution authority without granting artifact access.
type NativeRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// Quality records gaps and limitations in the observed history.
type Quality string

// QualityComplete and related values disclose the limits of available history.
const (
	QualityComplete   Quality = "complete"
	QualityPartial    Quality = "partial"
	QualityDropped    Quality = "dropped"
	QualityExpired    Quality = "expired"
	QualityNativeOnly Quality = "native_only"
	QualityLegacy     Quality = "legacy_unclassified"
)

// NextAction names a host-reviewed next step and an opaque resource reference.
type NextAction struct {
	ID          string `json:"id"`
	ResourceRef string `json:"resource_ref,omitempty"`
}

// Result is a native host-owned semantic result, never parsed generically from
// a model response, remote JSON, a log line or Execute's arbitrary text.
type Result struct {
	Outcome           Outcome           `json:"outcome"`
	DispatchScope     string            `json:"dispatch_scope,omitempty"`
	DispatchState     DispatchState     `json:"dispatch_state"`
	EffectKind        EffectKind        `json:"effect_kind"`
	EffectState       EffectState       `json:"effect_state"`
	Verification      Verification      `json:"verification"`
	VerificationScope VerificationScope `json:"verification_scope,omitempty"`
	VerifierRef       string            `json:"verifier_ref,omitempty"`
	CheckedAt         time.Time         `json:"checked_at,omitempty"`
	Cause             *Cause            `json:"cause,omitempty"`
	CauseEvidence     []Evidence        `json:"cause_evidence,omitempty"`
	Facts             []Fact            `json:"facts,omitempty"`
	NextActions       []NextAction      `json:"next_actions,omitempty"`
	NativeRef         *NativeRef        `json:"native_ref,omitempty"`
	UsageAttemptRef   string            `json:"usage_attempt_ref,omitempty"`
}

// Observation correlates one invocation attempt with its scoped native result.
type Observation struct {
	SchemaVersion       int       `json:"schema_version"`
	ProcessID           string    `json:"process_id,omitempty"`
	Scope               Scope     `json:"scope"`
	RootID              string    `json:"root_id"`
	OperationID         string    `json:"operation_id"`
	AttemptID           string    `json:"attempt_id"`
	ParentAttemptID     string    `json:"parent_attempt_id,omitempty"`
	Source              string    `json:"source"`
	Family              Family    `json:"family"`
	Action              string    `json:"action"`
	BindingRevision     string    `json:"binding_revision,omitempty"`
	Lifecycle           Lifecycle `json:"lifecycle"`
	Stage               string    `json:"stage,omitempty"`
	StartedAt           time.Time `json:"started_at"`
	FinishedAt          time.Time `json:"finished_at,omitempty"`
	ObservedAt          time.Time `json:"observed_at"`
	Sequence            uint64    `json:"sequence"`
	Quality             Quality   `json:"observation_quality"`
	ReusedFromAttemptID string    `json:"reused_from_attempt_id,omitempty"`
	Result              Result    `json:"result"`
}

// Cipher is compatible with the application vault; payloads are encrypted
// before entering the durable projection queue, never stored as raw JSON.
type Cipher interface {
	Encrypt(string) (string, error)
	Decrypt(string) (string, error)
}

// StoredRecord contains encrypted observation data and opaque query/fencing metadata.
type StoredRecord struct {
	AttemptID       string
	RootID          string
	OperationID     string
	ParentAttemptID string
	Scope           Scope
	Sequence        uint64
	StartedAt       time.Time
	ObservedAt      time.Time
	ExpiresAt       time.Time
	Terminal        bool
	Ciphertext      string
	ReservedBytes   int64
}

// Query defines bounded scoped keyset pagination over immutable attempt ordering.
type Query struct {
	Limit          int
	RootID         string
	Before         time.Time
	AfterStartedAt time.Time
	AfterAttemptID string
}

// Repository methods enforce exact owner/domain/conversation and generation.
// SaveBatch must recheck epoch/tombstone after reserving the SQLite writer, in
// the same short transaction as upsert; stale observations are discarded.
type Repository interface {
	Epoch(context.Context, Scope) (uint64, error)
	SaveBatch(context.Context, []StoredRecord) error
	Get(context.Context, Scope, string) (StoredRecord, error)
	List(context.Context, Scope, Query) ([]StoredRecord, error)
	Purge(context.Context, Scope) error
	Cleanup(context.Context, time.Time, int) (int, error)
}

// Page returns authorized observations with an encrypted continuation cursor.
type Page struct {
	Items      []Observation `json:"items"`
	NextCursor string        `json:"next_cursor,omitempty"`
	Quality    Quality       `json:"observation_quality"`
}

// ControlRecord is a durable replay fence, separate from lossy observations.
// Plan states/steps are encrypted; only opaque indexing/CAS metadata is clear.
type ControlRecord struct {
	ID            string
	Scope         Scope
	Revision      uint64
	RunID         string
	CreatedAt     time.Time
	ExpiresAt     time.Time
	Terminal      bool
	Ciphertext    string
	ReservedBytes int64
}

// ControlRepository persists encrypted replay fences with atomic scope-checked CAS.
type ControlRepository interface {
	CreateControl(context.Context, ControlRecord) error
	GetControl(context.Context, Scope, string) (ControlRecord, error)
	CompareAndSwapControl(context.Context, Scope, string, uint64, ControlRecord) (bool, error)
}
