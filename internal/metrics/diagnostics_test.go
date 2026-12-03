package metrics

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

type diagnosticStatsFixture struct{}

func (diagnosticStatsFixture) Stats() diagnostics.Stats {
	return diagnostics.Stats{LastFlushUnixNano: time.Now().Add(-time.Second).UnixNano(), WriteLatencyCount: 2, WriteLatencyNanos: 2000, Outcomes: []diagnostics.OutcomeCount{{Family: diagnostics.FamilySSH, Outcome: diagnostics.OutcomeFailed, Count: 5}, {Family: "PRIVATE-OWNER-CANARY", Outcome: diagnostics.OutcomeFailed, Count: 1}}, CheckOutcomes: []diagnostics.CheckOutcomeCount{{CheckID: "oauth_refresh", Family: diagnostics.FamilyGoogle, Outcome: diagnostics.OutcomeSucceeded, Verification: diagnostics.VerificationVerified, Recovery: "verified", Count: 7}, {CheckID: "PRIVATE-OWNER-CANARY", Family: diagnostics.FamilyGoogle, Outcome: diagnostics.OutcomeFailed, Verification: diagnostics.VerificationFailed, Recovery: "unknown", Count: 1}}, Queued: 2, QueueBytes: 1024, Dropped: 3, MaintenanceFailures: 1, MaintenanceDegraded: true, Aggregates: []diagnostics.AggregateCount{{Family: diagnostics.FamilyDiagnostic, Category: diagnostics.CategoryAuthentication, Count: 4}, {Family: "PRIVATE-OWNER-CANARY", Category: "TOKEN-CANARY", Count: 1}}}
}

func TestDiagnosticScrapeHasOnlyFiniteOperationalLabels(t *testing.T) {
	handler := NewDiagnosticMetrics(diagnosticStatsFixture{})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest("GET", "/metrics", http.NoBody))
	body, err := io.ReadAll(response.Result().Body)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, forbidden := range []string{"CANARY", "owner_id", "conversation_id", "operation_id", "instance_id", "provider=", "model="} {
		if strings.Contains(text, forbidden) {
			t.Fatal("private/unbounded metric label", forbidden)
		}
	}
	for _, expected := range []string{"iulita_diagnostics_queued_records 2", "iulita_diagnostics_dropped_total 3", `category="authentication",family="diagnostic"} 4`, `family="ssh",outcome="failed"} 5`, `check_id="oauth_refresh",family="google",outcome="succeeded",recovery="verified",verification="verified"} 7`, "iulita_diagnostics_write_duration_seconds_count 2", "iulita_diagnostics_flush_age_seconds", "iulita_diagnostics_last_flush_timestamp_seconds"} {
		if !strings.Contains(text, expected) {
			t.Fatal("missing operational evidence", expected, text)
		}
	}
}
