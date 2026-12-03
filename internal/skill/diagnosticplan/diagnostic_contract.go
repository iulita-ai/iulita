package diagnosticplan

import (
	"encoding/json"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"
)

// RequiredDiagnosticProof never promotes control completion to the original goal's proof.
func (s *Skill) RequiredDiagnosticProof(input json.RawMessage) diagnostics.VerificationScope {
	return skill.ReviewedDiagnosticProof(s.Name(), input)
}
