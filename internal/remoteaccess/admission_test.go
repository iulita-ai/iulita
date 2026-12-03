package remoteaccess

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExecuteAdmissionRejectionsHaveSourceProofWithoutTransport(t *testing.T) {
	for _, test := range []struct {
		name   string
		reason AdmissionReason
		change func(*testing.T, *Service, *Scope, *ExecuteRequest)
	}{
		{"invalid_request", AdmissionRequestInvalid, func(_ *testing.T, _ *Service, _ *Scope, r *ExecuteRequest) { r.Command = "PRIVATE-COMMAND-CANARY\x00" }},
		{"missing_route", AdmissionRouteUnavailable, func(_ *testing.T, _ *Service, _ *Scope, r *ExecuteRequest) {
			r.RouteID = "PRIVATE-FOREIGN-ROUTE-CANARY"
		}},
		{"foreign_route", AdmissionRouteUnavailable, func(_ *testing.T, s *Service, _ *Scope, r *ExecuteRequest) {
			v := s.data.Routes[r.RouteID]
			v.OwnerID = "foreign-owner"
			s.data.Routes[r.RouteID] = v
		}},
		{"disabled_route", AdmissionRouteUnavailable, func(_ *testing.T, s *Service, _ *Scope, r *ExecuteRequest) {
			v := s.data.Routes[r.RouteID]
			v.Enabled = false
			s.data.Routes[r.RouteID] = v
		}},
		{"grant", AdmissionGrantDenied, func(_ *testing.T, s *Service, _ *Scope, _ *ExecuteRequest) { clear(s.data.Grants) }},
		{"caller", AdmissionGrantDenied, func(_ *testing.T, _ *Service, sc *Scope, _ *ExecuteRequest) { sc.CallerID = "other-caller" }},
		{"model_output", AdmissionModelOutputDenied, func(_ *testing.T, _ *Service, _ *Scope, r *ExecuteRequest) { r.ModelOutput = true }},
		{"service", AdmissionServiceUnavailable, func(_ *testing.T, s *Service, _ *Scope, _ *ExecuteRequest) { s.data.Enabled = false }},
		{"principal", AdmissionAccessUnavailable, func(_ *testing.T, s *Service, _ *Scope, _ *ExecuteRequest) {
			s.SetPrincipalChecker(func(context.Context, string) bool { return false })
		}},
		{"executor", AdmissionExecutorUnavailable, func(_ *testing.T, s *Service, _ *Scope, _ *ExecuteRequest) { s.transport = nil }},
		{"vault", AdmissionVaultUnavailable, func(_ *testing.T, s *Service, _ *Scope, _ *ExecuteRequest) { s.vault = nil }},
		{"identity", AdmissionIdentityUnavailable, func(_ *testing.T, s *Service, _ *Scope, _ *ExecuteRequest) { clear(s.data.Identities) }},
		{"credential", AdmissionAuthMaterialUnavailable, func(_ *testing.T, s *Service, _ *Scope, _ *ExecuteRequest) {
			for id, v := range s.data.Identities {
				v.CredentialRef = "PRIVATE-MISSING-CREDENTIAL"
				s.data.Identities[id] = v
			}
		}},
		{"plan_changed", AdmissionPlanChanged, func(_ *testing.T, _ *Service, _ *Scope, r *ExecuteRequest) { r.ExpectedPlanHash = "old-plan" }},
		{"concurrency", AdmissionConcurrencyLimit, func(_ *testing.T, s *Service, sc *Scope, _ *ExecuteRequest) {
			s.data.Executions["one"] = Execution{OwnerID: sc.OwnerID, State: "awaiting_approval"}
			s.data.Executions["two"] = Execution{OwnerID: sc.OwnerID, State: "dispatch_started"}
		}},
		{"quota", AdmissionExecutionQuota, func(_ *testing.T, s *Service, sc *Scope, _ *ExecuteRequest) {
			for range 1000 {
				id := newID()
				s.data.Executions[id] = Execution{OwnerID: sc.OwnerID}
			}
		}},
		{"intent_storage", AdmissionIntentStorageUnavailable, func(t *testing.T, s *Service, _ *Scope, _ *ExecuteRequest) {
			path := filepath.Join(t.TempDir(), "PRIVATE-STORAGE-CANARY")
			if err := os.WriteFile(path, []byte("not a directory"), 0o600); err != nil {
				t.Fatal(err)
			}
			s.path = filepath.Join(path, "catalog.json")
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, sc, req, transport := setupService(t)
			test.change(t, s, &sc, &req)
			confirmations := 0
			x, err := s.Execute(context.Background(), sc, req, func(context.Context, Approval) (bool, error) { confirmations++; return true, nil })
			reason, proved := AdmissionReasonOf(err)
			if !proved || reason != test.reason || !errors.Is(err, ErrDenied) || x.ID != "" || transport.calls != 0 || confirmations != 0 {
				t.Fatalf("wrong local admission boundary: reason=%s proved=%t err=%v id=%q calls=%d confirmations=%d", reason, proved, err, x.ID, transport.calls, confirmations)
			}
			if strings.Contains(err.Error(), "PRIVATE-") || strings.Contains(err.Error(), "foreign-owner") || strings.Contains(err.Error(), "127.0.0.1") {
				t.Fatal("private admission data escaped", err)
			}
		})
	}
}

func TestPlanFailureIsNotDispatchProofUntilInitialExecuteAdmission(t *testing.T) {
	s, sc, req, transport := setupService(t)
	missing := req
	missing.RouteID = "missing"
	_, previewErr := s.Preview(sc, missing)
	if _, proved := AdmissionReasonOf(previewErr); proved || !errors.Is(previewErr, ErrDenied) {
		t.Fatal("a reusable current-authority plan check became no-dispatch proof", previewErr)
	}
	_, earlyErr := s.Execute(context.Background(), sc, missing, func(context.Context, Approval) (bool, error) { return true, nil })
	if reason, proved := AdmissionReasonOf(earlyErr); !proved || reason != AdmissionRouteUnavailable {
		t.Fatal("initial execute did not promote native plan rejection", earlyErr)
	}
	transport.run = func(context.Context) (TransportResult, error) {
		return TransportResult{Dispatched: true}, rejectPlan(AdmissionGrantDenied)
	}
	x, lateErr := s.Execute(context.Background(), sc, req, func(context.Context, Approval) (bool, error) { return true, nil })
	if _, proved := AdmissionReasonOf(lateErr); proved || transport.calls != 1 || x.State != "unknown_outcome" {
		t.Fatal("post-transport recheck erased possible effects", x, lateErr)
	}
	for _, legacy := range []error{ErrDenied, errors.New("remote access admission rejected: ssh_route_unavailable")} {
		if _, proved := AdmissionReasonOf(legacy); proved {
			t.Fatal("legacy text became source proof")
		}
	}
}
