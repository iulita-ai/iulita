package tokenusage

import (
	"encoding/json"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"
)

// RequiredDiagnosticProof declares the exact reviewed action postcondition.
func (s *TokenStatsSkill) RequiredDiagnosticProof(input json.RawMessage) diagnostics.VerificationScope {
	return skill.ReviewedDiagnosticProof(s.Name(), input)
}
