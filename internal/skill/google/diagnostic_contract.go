package google

import (
	"encoding/json"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"
)

// RequiredDiagnosticProof declares the exact reviewed action postcondition.
func (s *AuthSkill) RequiredDiagnosticProof(input json.RawMessage) diagnostics.VerificationScope {
	return skill.ReviewedDiagnosticProof(s.Name(), input)
}

// RequiredDiagnosticProof declares the exact reviewed action postcondition.
func (s *CalendarSkill) RequiredDiagnosticProof(input json.RawMessage) diagnostics.VerificationScope {
	return skill.ReviewedDiagnosticProof(s.Name(), input)
}

// RequiredDiagnosticProof declares the exact reviewed action postcondition.
func (s *ContactsSkill) RequiredDiagnosticProof(input json.RawMessage) diagnostics.VerificationScope {
	return skill.ReviewedDiagnosticProof(s.Name(), input)
}

// RequiredDiagnosticProof declares the exact reviewed action postcondition.
func (s *MailSkill) RequiredDiagnosticProof(input json.RawMessage) diagnostics.VerificationScope {
	return skill.ReviewedDiagnosticProof(s.Name(), input)
}

// RequiredDiagnosticProof declares the exact reviewed action postcondition.
func (s *TasksSkill) RequiredDiagnosticProof(input json.RawMessage) diagnostics.VerificationScope {
	return skill.ReviewedDiagnosticProof(s.Name(), input)
}
