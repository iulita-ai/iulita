package diagnostics

import (
	"context"
	"testing"
	"time"
)

type maintenanceRepo struct {
	Repository
	failure bool
}

func (r *maintenanceRepo) Cleanup(context.Context, time.Time, int) (int, error) {
	if r.failure {
		return 0, ErrUnavailable
	}
	return 0, nil
}
func TestMaintenanceUnavailableIsVisibleAndRecovers(t *testing.T) {
	repo := &maintenanceRepo{Repository: newMemoryRepository(), failure: true}
	s, err := NewService(repo, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	s.maintenanceOnce()
	if got := s.Stats(); got.MaintenanceFailures != 1 || !got.MaintenanceDegraded || got.LastCleanupUnix != 0 {
		t.Fatal(got)
	}
	repo.failure = false
	s.maintenanceOnce()
	if got := s.Stats(); got.MaintenanceFailures != 1 || got.MaintenanceDegraded || got.LastCleanupUnix == 0 {
		t.Fatal(got)
	}
}

func TestReviewedMCPFamilyIsExplicit(t *testing.T) {
	for _, name := range []string{"mcp_connections", "mcp_setup_link", "mcp_connection_draft", "mcp_connection_action", "mcp_search_tools", "mcp_describe_tool", "mcp_call_tool", "mcp_resources", "mcp_read_resource", "mcp_prompts", "mcp_get_prompt", "mcp_execution_status", "mcp_cancel"} {
		if FamilyForTool(name) != FamilyMCP {
			t.Fatal(name)
		}
	}
	if FamilyForTool("mcp_external_unreviewed") != FamilyLegacy {
		t.Fatal("external name borrowed native classification")
	}
}
