package skill

// DiagnosticCoverage reports runtime adapter inventory without external tool
// names, owner IDs, arguments or manifests. Observed legacy calls remain
// unverified; counts are not a claim about every action's semantic coverage.
type DiagnosticCoverage struct {
	Registered              int `json:"registered"`
	Enabled                 int `json:"enabled"`
	NativeAdapters          int `json:"native_adapters"`
	LegacyUnclassified      int `json:"legacy_unclassified"`
	BuiltinActions          int `json:"builtin_actions"`
	VerifiedActions         int `json:"verified_actions"`
	NativeOutcomeActions    int `json:"native_outcome_actions"`
	MissingBuiltinContracts int `json:"missing_builtin_contracts"`
}

// DiagnosticCoverage counts reviewed runtime contracts without exposing external names or user context.
// These denominators describe declared coverage; they never report live provider health.
func (r *Registry) DiagnosticCoverage() DiagnosticCoverage {
	if r == nil {
		return DiagnosticCoverage{}
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var coverage DiagnosticCoverage
	for name, s := range r.skills {
		coverage.Registered++
		if !r.disabled[name] && r.hasCapabilities(s) {
			coverage.Enabled++
		}
		descriptor, reviewed := ReviewedDiagnosticDescriptor(name)
		if r.builtins[name] && reviewed {
			coverage.NativeAdapters++
			coverage.BuiltinActions += len(descriptor.Actions)
			for i := range descriptor.Actions {
				switch descriptor.Actions[i].Level {
				case DiagnosticVerified:
					coverage.VerifiedActions++
				case DiagnosticNative:
					coverage.NativeOutcomeActions++
				}
			}
		} else {
			coverage.LegacyUnclassified++
			if r.builtins[name] {
				coverage.MissingBuiltinContracts++
			}
		}
	}
	return coverage
}
