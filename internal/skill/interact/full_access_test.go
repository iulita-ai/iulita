package interact

import (
	"context"
	"testing"
)

func TestFullAccessRequiresLiveOwnerGrant(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if FullAccess(ctx, "owner") {
		t.Fatal("enabled by default")
	}
	enabled := true
	ctx = WithFullAccess(ctx, func(_ context.Context, owner string) bool {
		return enabled && owner == "owner"
	})
	if !FullAccess(ctx, "owner") || FullAccess(ctx, "") || FullAccess(ctx, "other") || FullAccess(WithFullAccess(ctx, nil), "owner") {
		t.Fatal("grant escaped its owner or scope")
	}
	enabled = false
	if FullAccess(ctx, "owner") {
		t.Fatal("cached an earlier grant")
	}
	enabled = true
	cancel()
	if FullAccess(ctx, "owner") {
		t.Fatal("canceled turn retained grant")
	}
}

func TestCanAutoConfirmOnlyReviewedOperations(t *testing.T) {
	for _, reason := range []string{ConfirmSSHCommand, ConfirmMCP, ConfirmMutation, ConfirmLargeDownload, ConfirmDiagnosticPlan} {
		if !CanAutoConfirm(reason) {
			t.Errorf("unexpected prompt for %q", reason)
		}
	}
	for _, reason := range []string{"", "unknown", ConfirmInsecureCredential, ConfirmSensitiveEgress} {
		if CanAutoConfirm(reason) {
			t.Errorf("unexpected automatic approval for %q", reason)
		}
	}
}
