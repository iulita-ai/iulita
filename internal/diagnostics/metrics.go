package diagnostics

import "sort"

// OutcomeCount counts validated terminal observation emissions, independently
// from whether their optional projection write succeeds.
type OutcomeCount struct {
	Family  Family  `json:"family"`
	Outcome Outcome `json:"outcome"`
	Count   uint64  `json:"count"`
}

// CheckOutcome contains only reviewed finite labels from a returned native
// check/verifier. It carries no run, owner, resource, provider or private text.
type CheckOutcome struct {
	CheckID      string       `json:"check_id"`
	Family       Family       `json:"family"`
	Outcome      Outcome      `json:"outcome"`
	Verification Verification `json:"verification"`
	Recovery     string       `json:"recovery"`
}

// CheckOutcomeCount counts returned checks rather than claiming that a result
// was durably persisted or that the original user's goal was accomplished.
type CheckOutcomeCount struct {
	CheckID      string       `json:"check_id"`
	Family       Family       `json:"family"`
	Outcome      Outcome      `json:"outcome"`
	Verification Verification `json:"verification"`
	Recovery     string       `json:"recovery"`
	Count        uint64       `json:"count"`
}

type outcomeKey struct {
	family  Family
	outcome Outcome
}

func validMetricCheck(id string) bool {
	switch id {
	case "journal_status", "tool_configuration", "mcp_connection_status", "mcp_execution_status", "ssh_route_status", "ssh_execution_status", "model_profile_status", "google_account_status", "slack_account_status", "mcp_connection_check", "ssh_connectivity", "oauth_refresh", "connection_reconnect", "retry_safe_read", "reconcile_operation":
		return true
	}
	return false
}

// ValidCheckOutcome reports whether all fields belong to the closed metric
// vocabulary. A syntactically valid arbitrary descriptor ID is still rejected.
func ValidCheckOutcome(event CheckOutcome) bool {
	if !validMetricCheck(event.CheckID) || !families[event.Family] || !validMetricOutcome(event.Outcome) {
		return false
	}
	switch event.Verification {
	case VerificationVerified, VerificationUnverified, VerificationFailed, VerificationNotApplicable:
	default:
		return false
	}
	switch event.Recovery {
	case "none", "verified", "problem_persists", "unverified", "unknown":
		return true
	}
	return false
}

func validMetricOutcome(outcome Outcome) bool {
	switch outcome {
	case OutcomePending, OutcomeSucceeded, OutcomeFailed, OutcomePartial, OutcomeBlocked, OutcomeCancelled, OutcomeUnknown, OutcomeUnverified:
		return true
	}
	return false
}

func (p *PlanService) observeCheck(def CheckDefinition, result Result, failed, verified bool) {
	if p.options.ObserveCheckOutcome == nil {
		return
	}
	event := CheckOutcome{CheckID: def.ID, Family: def.Family, Outcome: result.Outcome, Verification: result.Verification, Recovery: "none"}
	if def.Repair {
		switch {
		case result.Outcome == OutcomeUnknown || result.EffectState == EffectStateUnknown:
			event.Recovery = "unknown"
		case !failed && verified && result.Outcome == OutcomeSucceeded && result.Verification == VerificationVerified && result.VerificationScope == def.VerificationScope && result.VerifierRef == def.VerifierRef:
			event.Recovery = "verified"
		case verified && result.Outcome == OutcomeFailed:
			event.Recovery = "problem_persists"
		default:
			event.Recovery = "unverified"
		}
	}
	if ValidCheckOutcome(event) {
		p.options.ObserveCheckOutcome(event)
	}
}

// RecordCheckOutcome increments bounded process metrics without retaining any
// personal plan identifier. It is installed only by trusted bootstrap code.
func (s *Service) RecordCheckOutcome(event CheckOutcome) {
	if !s.ObserveEnabled() || !ValidCheckOutcome(event) {
		return
	}
	s.aggregateMu.Lock()
	defer s.aggregateMu.Unlock()
	if s.checkOutcomes == nil {
		s.checkOutcomes = map[CheckOutcome]uint64{}
	}
	s.checkOutcomes[event]++
}

func (s *Service) recordOutcome(family Family, outcome Outcome) {
	s.aggregateMu.Lock()
	defer s.aggregateMu.Unlock()
	if s.outcomes == nil {
		s.outcomes = map[outcomeKey]uint64{}
	}
	s.outcomes[outcomeKey{family, outcome}]++
}

func (s *Service) metricSnapshot() ([]OutcomeCount, []CheckOutcomeCount) {
	s.aggregateMu.Lock()
	defer s.aggregateMu.Unlock()
	normalized := make([]OutcomeCount, 0, len(s.outcomes))
	checks := make([]CheckOutcomeCount, 0, len(s.checkOutcomes))
	for key, count := range s.outcomes {
		normalized = append(normalized, OutcomeCount{Family: key.family, Outcome: key.outcome, Count: count})
	}
	for event, count := range s.checkOutcomes {
		checks = append(checks, CheckOutcomeCount{CheckID: event.CheckID, Family: event.Family, Outcome: event.Outcome, Verification: event.Verification, Recovery: event.Recovery, Count: count})
	}
	sort.Slice(normalized, func(i, j int) bool {
		if normalized[i].Family != normalized[j].Family {
			return normalized[i].Family < normalized[j].Family
		}
		return normalized[i].Outcome < normalized[j].Outcome
	})
	sort.Slice(checks, func(i, j int) bool {
		a, b := &checks[i], &checks[j]
		if a.CheckID != b.CheckID {
			return a.CheckID < b.CheckID
		}
		if a.Family != b.Family {
			return a.Family < b.Family
		}
		if a.Outcome != b.Outcome {
			return a.Outcome < b.Outcome
		}
		if a.Verification != b.Verification {
			return a.Verification < b.Verification
		}
		return a.Recovery < b.Recovery
	})
	return normalized, checks
}
