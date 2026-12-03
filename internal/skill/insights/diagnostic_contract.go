package insights

import (
	"encoding/json"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"
)

// RequiredDiagnosticProof declares the exact reviewed action postcondition.
func (s *DismissInsightSkill) RequiredDiagnosticProof(input json.RawMessage) diagnostics.VerificationScope {
	return skill.ReviewedDiagnosticProof(s.Name(), input)
}

// RequiredDiagnosticProof declares the exact reviewed action postcondition.
func (s *ListInsightsSkill) RequiredDiagnosticProof(input json.RawMessage) diagnostics.VerificationScope {
	return skill.ReviewedDiagnosticProof(s.Name(), input)
}

// RequiredDiagnosticProof declares the exact reviewed action postcondition.
func (s *PromoteInsightSkill) RequiredDiagnosticProof(input json.RawMessage) diagnostics.VerificationScope {
	return skill.ReviewedDiagnosticProof(s.Name(), input)
}
