package diagnostics

import "context"

type diagnosticAdmissionRepository interface{ CheckDiagnosticAdmission(context.Context) error }

func (p *PlanService) admitStorage(ctx context.Context) error {
	if admission, ok := p.repo.(diagnosticAdmissionRepository); ok {
		return admission.CheckDiagnosticAdmission(ctx)
	}
	return nil
}
