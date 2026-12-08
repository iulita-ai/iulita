package handlers

import "context"

// PausedMemoryTask retires a persisted legacy task without reading its payload.
// It cannot be reenabled using scheduler settings or the manual job trigger.
type PausedMemoryTask string

// Type identifies the retired task type.
func (t PausedMemoryTask) Type() string { return string(t) }

// Handle settles a retired task without executing its archived payload.
func (t PausedMemoryTask) Handle(context.Context, string) (string, error) {
	return `{"status":"skipped","reason":"legacy_memory_paused"}`, nil
}
