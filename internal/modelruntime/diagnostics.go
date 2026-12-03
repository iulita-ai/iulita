package modelruntime

import (
	"context"
	"fmt"
)

// DiagnosticProfileState is the bounded model control view for an authorized actor.
type DiagnosticProfileState struct {
	BindingRevision string
	Configured      bool
	Eligible        bool
	Suspended       bool
}

// DiagnosticProfile returns local metadata after the normal model administrator
// gate; it never sends a paid model request or exports endpoint/credential data.
func (m *Manager) DiagnosticProfile(ctx context.Context, actor, id string) (DiagnosticProfileState, error) {
	if err := m.authorizeActor(ctx, actor); err != nil {
		return DiagnosticProfileState{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return DiagnosticProfileState{}, failure("runtime_stopped", "Model runtime is stopping", 503)
	}
	for i := range m.state.Settings.Profiles {
		profile := &m.state.Settings.Profiles[i]
		if profile.ID != id {
			continue
		}
		connection, ok := m.state.Connections[profile.Connection]
		if !ok {
			return DiagnosticProfileState{}, failure("profile_unavailable", "Model profile is unavailable", 404)
		}
		suspended := !connection.Connection.Enabled
		if _, blocked := m.state.Denied[connection.Connection.Generation]; blocked {
			suspended = true
		}
		eligible := false
		for _, view := range m.profileViewsLocked(m.state.Settings, m.state.Connections, m.state.Evidence) {
			if view.ID == id {
				eligible = view.Eligibility == "production_eligible" || view.Eligibility == "legacy_preserved"
				if view.Eligibility == "suspended" {
					suspended = true
				}
			}
		}
		return DiagnosticProfileState{BindingRevision: fmt.Sprintf("models-%d-%s", m.state.Revision, connection.Connection.Generation), Configured: connection.Secret != "" || connection.Connection.Provider == "ollama", Eligible: !suspended && eligible, Suspended: suspended}, nil
	}
	return DiagnosticProfileState{}, failure("profile_unavailable", "Model profile is unavailable", 404)
}
