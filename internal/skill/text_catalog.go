package skill

import "sort"

// TextInstruction describes a standalone instruction that the dashboard may
// add to one turn. Tool manifests continue to use their execution policies.
type TextInstruction struct {
	ID          string
	Description string
	Text        string
}

// BrowserInstructions returns enabled text instructions that the browser can attach to a turn.
func (r *Registry) BrowserInstructions() []TextInstruction {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]TextInstruction, 0)
	for _, m := range r.manifests {
		if m.Type != TextOnly || m.Name == "" || len(m.Name) > 128 || m.SystemPrompt == "" || len(m.SystemPrompt) > 12<<10 ||
			len(m.Capabilities) != 0 || r.isGroupDisabled(m.Name) || !r.groupAvailable(m.Name) || m.External != nil && m.External.HasCode {
			continue
		}
		out = append(out, TextInstruction{ID: m.Name, Description: m.Description, Text: m.SystemPrompt})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
