package skill

// DiagnosticCoverage reports runtime adapter inventory without external tool
// names, owner IDs, arguments or manifests. Observed legacy calls remain
// unverified; counts are not a claim about every action's semantic coverage.
type DiagnosticCoverage struct {
	Registered         int `json:"registered"`
	Enabled            int `json:"enabled"`
	NativeAdapters     int `json:"native_adapters"`
	LegacyUnclassified int `json:"legacy_unclassified"`
}

// DiagnosticCoverage counts runtime adapter types without exposing external names or user context.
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
		_, reporter := s.(DiagnosticReporter)
		_, proof := s.(DiagnosticProofDeclarer)
		_, rich := s.(ResultExecutor)
		if r.builtins[name] && proof && (reporter || rich) {
			coverage.NativeAdapters++
		} else {
			coverage.LegacyUnclassified++
		}
	}
	return coverage
}
