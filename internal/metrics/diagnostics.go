package metrics

import (
	"net/http"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// DiagnosticStatsSource exposes only finite aggregate operational state.
type DiagnosticStatsSource interface{ Stats() diagnostics.Stats }

type diagnosticCollector struct {
	source                                                                                     DiagnosticStatsSource
	queue, bytes, dropped, persisted, failed, invalid, maintenance, degraded, cleanup, denials *prometheus.Desc
	flush, flushAge, writeCount, writeNanos, outcomes, checks                                  *prometheus.Desc
}

// NewDiagnosticMetrics returns an isolated scrape handler. Registration of the
// HTTP endpoint must require current administrator authentication; this registry
// deliberately excludes unrelated collectors with private/unbounded labels.
func NewDiagnosticMetrics(source DiagnosticStatsSource) http.Handler {
	description := func(name, help string) *prometheus.Desc {
		return prometheus.NewDesc("iulita_diagnostics_"+name, help, nil, nil)
	}
	collector := &diagnosticCollector{source: source,
		flush:       description("last_flush_timestamp_seconds", "Timestamp of the last successful projection flush; zero before any flush."),
		flushAge:    description("flush_age_seconds", "Seconds since the last successful projection flush; zero before any flush. Consult last_flush_timestamp_seconds."),
		writeCount:  description("write_duration_seconds_count", "Attempted bounded projection batches, including failures."),
		writeNanos:  description("write_duration_seconds_sum", "Cumulative duration in seconds of attempted bounded projection batches."),
		outcomes:    prometheus.NewDesc("iulita_diagnostics_normalized_outcomes_total", "Validated terminal native observation emissions, not unique user requests.", []string{"family", "outcome"}, nil),
		checks:      prometheus.NewDesc("iulita_diagnostics_check_outcomes_total", "Returned reviewed checks and recovery verification, not original goal completion.", []string{"check_id", "family", "outcome", "verification", "recovery"}, nil),
		queue:       description("queued_records", "Current records in the bounded diagnostic queue."),
		bytes:       description("queued_bytes", "Current reserved diagnostic queue bytes."),
		dropped:     description("dropped_total", "Projection records lost without changing native execution authority."),
		persisted:   description("persisted_total", "Projection rows successfully offered to durable storage."),
		failed:      description("write_failures_total", "Failed bounded projection batches."),
		invalid:     description("invalid_records_total", "Projection records rejected by the closed schema or scope."),
		maintenance: description("maintenance_failures_total", "Failed cleanup attempts, including unavailable writers."),
		degraded:    description("maintenance_degraded", "Whether the last cleanup attempt failed."),
		cleanup:     description("last_cleanup_timestamp_seconds", "Timestamp of the last successful cleanup."),
		denials:     prometheus.NewDesc("iulita_diagnostics_unscoped_failures_total", "Process-only failures without personal execution history.", []string{"family", "category"}, nil),
	}
	registry := prometheus.NewRegistry()
	registry.MustRegister(collector)
	return promhttp.HandlerFor(registry, promhttp.HandlerOpts{EnableOpenMetrics: true})
}

// Describe reports the closed set of operational metric descriptors.
func (c *diagnosticCollector) Describe(out chan<- *prometheus.Desc) {
	for _, descriptor := range []*prometheus.Desc{c.queue, c.bytes, c.dropped, c.persisted, c.failed, c.invalid, c.maintenance, c.degraded, c.cleanup, c.denials, c.flush, c.flushAge, c.writeCount, c.writeNanos, c.outcomes, c.checks} {
		out <- descriptor
	}
}

// Collect projects bounded process counters without private resource labels.
func (c *diagnosticCollector) Collect(out chan<- prometheus.Metric) {
	var stats diagnostics.Stats
	if c.source != nil {
		stats = c.source.Stats()
	}
	out <- prometheus.MustNewConstMetric(c.queue, prometheus.GaugeValue, float64(stats.Queued))
	out <- prometheus.MustNewConstMetric(c.bytes, prometheus.GaugeValue, float64(stats.QueueBytes))
	out <- prometheus.MustNewConstMetric(c.dropped, prometheus.CounterValue, float64(stats.Dropped))
	out <- prometheus.MustNewConstMetric(c.persisted, prometheus.CounterValue, float64(stats.Persisted))
	out <- prometheus.MustNewConstMetric(c.failed, prometheus.CounterValue, float64(stats.WriteFailures))
	out <- prometheus.MustNewConstMetric(c.invalid, prometheus.CounterValue, float64(stats.Invalid))
	out <- prometheus.MustNewConstMetric(c.maintenance, prometheus.CounterValue, float64(stats.MaintenanceFailures))
	degraded := 0.0
	if stats.MaintenanceDegraded {
		degraded = 1
	}
	out <- prometheus.MustNewConstMetric(c.degraded, prometheus.GaugeValue, degraded)
	out <- prometheus.MustNewConstMetric(c.cleanup, prometheus.GaugeValue, float64(stats.LastCleanupUnix))
	out <- prometheus.MustNewConstMetric(c.flush, prometheus.GaugeValue, float64(stats.LastFlushUnixNano)/1e9)
	age := 0.0
	if stats.LastFlushUnixNano > 0 {
		age = time.Since(time.Unix(0, stats.LastFlushUnixNano)).Seconds()
		if age < 0 {
			age = 0
		}
	}
	out <- prometheus.MustNewConstMetric(c.flushAge, prometheus.GaugeValue, age)
	out <- prometheus.MustNewConstMetric(c.writeCount, prometheus.CounterValue, float64(stats.WriteLatencyCount))
	out <- prometheus.MustNewConstMetric(c.writeNanos, prometheus.CounterValue, float64(stats.WriteLatencyNanos)/1e9)
	for _, outcome := range stats.Outcomes {
		if !diagnosticMetricFamily(outcome.Family) || !diagnosticMetricOutcome(outcome.Outcome) {
			continue
		}
		out <- prometheus.MustNewConstMetric(c.outcomes, prometheus.CounterValue, float64(outcome.Count), string(outcome.Family), string(outcome.Outcome))
	}
	for _, event := range stats.CheckOutcomes {
		if !diagnostics.ValidCheckOutcome(diagnostics.CheckOutcome{CheckID: event.CheckID, Family: event.Family, Outcome: event.Outcome, Verification: event.Verification, Recovery: event.Recovery}) {
			continue
		}
		out <- prometheus.MustNewConstMetric(c.checks, prometheus.CounterValue, float64(event.Count), event.CheckID, string(event.Family), string(event.Outcome), string(event.Verification), event.Recovery)
	}
	// Drop unexpected labels rather than borrowing a private upstream string.
	for _, aggregate := range stats.Aggregates {
		if !diagnosticMetricFamily(aggregate.Family) || !diagnosticMetricCategory(aggregate.Category) {
			continue
		}
		out <- prometheus.MustNewConstMetric(c.denials, prometheus.CounterValue, float64(aggregate.Count), string(aggregate.Family), string(aggregate.Category))
	}
}

func diagnosticMetricFamily(family diagnostics.Family) bool {
	switch family {
	case diagnostics.FamilyLegacy, diagnostics.FamilyRequest, diagnostics.FamilyQueue, diagnostics.FamilyLLM, diagnostics.FamilySSH, diagnostics.FamilyHTTP, diagnostics.FamilyMCP, diagnostics.FamilyGoogle, diagnostics.FamilySlack, diagnostics.FamilyCraft, diagnostics.FamilyTasks, diagnostics.FamilyScheduler, diagnostics.FamilyStorage, diagnostics.FamilyWeather, diagnostics.FamilyMedia, diagnostics.FamilyDelivery, diagnostics.FamilyLocal, diagnostics.FamilyAgent, diagnostics.FamilySecretary, diagnostics.FamilyDiagnostic:
		return true
	}
	return false
}

func diagnosticMetricCategory(category diagnostics.Category) bool {
	switch category {
	case diagnostics.CategoryValidation, diagnostics.CategoryConfiguration, diagnostics.CategoryPolicy, diagnostics.CategoryConfirmation, diagnostics.CategoryAuthentication, diagnostics.CategoryAuthorization, diagnostics.CategoryNetwork, diagnostics.CategoryProtocol, diagnostics.CategoryProvider, diagnostics.CategoryRateLimit, diagnostics.CategoryAccountLimit, diagnostics.CategoryLocalResource, diagnostics.CategoryInternal, diagnostics.CategoryCancellation, diagnostics.CategoryUnknown:
		return true
	}
	return false
}

func diagnosticMetricOutcome(outcome diagnostics.Outcome) bool {
	switch outcome {
	case diagnostics.OutcomePending, diagnostics.OutcomeSucceeded, diagnostics.OutcomeFailed, diagnostics.OutcomePartial, diagnostics.OutcomeBlocked, diagnostics.OutcomeCancelled, diagnostics.OutcomeUnknown, diagnostics.OutcomeUnverified:
		return true
	}
	return false
}
