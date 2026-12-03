package remoteaccess

import "errors"

// AdmissionReason names a reviewed refusal before invoking the remote transport.
// Reasons never contain request data or disclose whether a foreign resource exists.
type AdmissionReason string

// AdmissionRequestInvalid and related reasons describe only local admission checks.
const (
	AdmissionRequestInvalid           AdmissionReason = "ssh_request_invalid"
	AdmissionAccessUnavailable        AdmissionReason = "ssh_access_unavailable"
	AdmissionServiceUnavailable       AdmissionReason = "ssh_service_unavailable"
	AdmissionRouteUnavailable         AdmissionReason = "ssh_route_unavailable"
	AdmissionGrantDenied              AdmissionReason = "ssh_grant_denied"
	AdmissionModelOutputDenied        AdmissionReason = "ssh_model_output_denied"
	AdmissionIdentityUnavailable      AdmissionReason = "ssh_identity_unavailable"
	AdmissionAuthMaterialUnavailable  AdmissionReason = "ssh_credential_unavailable"
	AdmissionVaultUnavailable         AdmissionReason = "ssh_vault_unavailable"
	AdmissionExecutorUnavailable      AdmissionReason = "ssh_executor_unavailable"
	AdmissionIntentStorageUnavailable AdmissionReason = "ssh_intent_storage_unavailable"
	AdmissionConcurrencyLimit         AdmissionReason = "ssh_concurrency_limit"
	AdmissionExecutionQuota           AdmissionReason = "ssh_execution_quota"
	AdmissionPlanChanged              AdmissionReason = "ssh_plan_changed"
	AdmissionConfirmationUnavailable  AdmissionReason = "confirmation_unavailable"
	AdmissionConfirmationExpired      AdmissionReason = "confirmation_expired"
)

type admissionRejection struct{ reason AdmissionReason }

func (e admissionRejection) Error() string {
	return "remote access admission rejected: " + string(e.reason)
}
func (e admissionRejection) Unwrap() error { return ErrDenied }

// RejectAdmission creates source evidence of a reviewed pre-transport refusal.
// Call only at branches which prove that this request has not invoked Transport.Run.
func RejectAdmission(reason AdmissionReason) error {
	switch reason {
	case AdmissionRequestInvalid, AdmissionAccessUnavailable, AdmissionServiceUnavailable, AdmissionRouteUnavailable, AdmissionGrantDenied, AdmissionModelOutputDenied, AdmissionIdentityUnavailable, AdmissionAuthMaterialUnavailable, AdmissionVaultUnavailable, AdmissionExecutorUnavailable, AdmissionIntentStorageUnavailable, AdmissionConcurrencyLimit, AdmissionExecutionQuota, AdmissionPlanChanged, AdmissionConfirmationUnavailable, AdmissionConfirmationExpired:
	default:
		reason = AdmissionAccessUnavailable
	}
	return admissionRejection{reason: reason}
}

// AdmissionReasonOf recognizes only typed source evidence, never error prose or an empty execution ID.
func AdmissionReasonOf(err error) (AdmissionReason, bool) {
	var rejection admissionRejection
	if !errors.As(err, &rejection) {
		return "", false
	}
	return rejection.reason, true
}

// Plan validation is also used by current-authority rechecks inside a running
// transport. Its reason alone therefore cannot prove pre-transport refusal.
type planRejection struct{ reason AdmissionReason }

func (e planRejection) Error() string         { return "remote access plan rejected: " + string(e.reason) }
func (e planRejection) Unwrap() error         { return ErrDenied }
func rejectPlan(reason AdmissionReason) error { return planRejection{reason: reason} }
func rejectBeforeTransport(err error) error {
	var rejection planRejection
	if errors.As(err, &rejection) {
		return RejectAdmission(rejection.reason)
	}
	return err
}
