package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestCodingRevisionDockerIsolationAndReceipt(t *testing.T) {
	socket, image := os.Getenv("IULITA_TEST_CODING_SOCKET"), os.Getenv("IULITA_TEST_CODING_IMAGE")
	if socket == "" || image == "" {
		t.Skip("local Docker image and socket required")
	}
	sourceDir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = sourceDir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.test",
			"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.test")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s (%v)", args, out, err)
		}
	}
	run("init", "-q")
	for path, content := range map[string]string{"value.txt": "old\n", ".env": "fixture only\n"} {
		if err := os.WriteFile(filepath.Join(sourceDir, path), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(sourceDir, "blocked-link")); err != nil {
		t.Fatal(err)
	}
	run("add", "--", "value.txt", ".env", "blocked-link")
	run("-c", "commit.gpgsign=false", "commit", "-qm", "fixture")
	ctx := context.Background()
	source, err := OpenSourceRepository(ctx, "owner", sourceDir)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "coding")
	command := []string{"/bin/sh", "-ec", `test "$(cat value.txt)" = new; test ! -e .env; test ! -e blocked-link; test ! -e /var/run/docker.sock; test "$(id -u)" = 65534; test ! -e /work/.git; printf 'fixture passed\n'`}
	c, err := OpenCoding(ctx, source, dir, socket, image, command)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	original, err := source.head(ctx)
	if err != nil {
		t.Fatal(err)
	}
	patch := "diff --git a/value.txt b/value.txt\n--- a/value.txt\n+++ b/value.txt\n@@ -1 +1 @@\n-old\n+new\n"
	conversation, id := uuid.NewString(), uuid.NewString()
	first, err := c.Prepare(ctx, "owner", conversation, id, original, patch)
	if err != nil {
		t.Fatal(err)
	}
	if _, operationErr := c.Prepare(ctx, "owner", conversation, id, original, strings.Replace(patch, "+new", "+other", 1)); !errors.Is(operationErr, ErrCodingConflict) {
		t.Fatalf("conflicting retry: %v", operationErr)
	}
	if _, operationErr := c.Revision(ctx, uuid.NewString(), id); !errors.Is(operationErr, ErrSourceNotFound) {
		t.Fatalf("foreign conversation read: %v", operationErr)
	}
	testKey := uuid.NewString()
	if _, operationErr := c.StartTest(ctx, conversation, id, first.Digest, testKey, func(context.Context) bool { return true }); operationErr != nil {
		t.Fatal(operationErr)
	}
	timeout := time.Now().Add(20 * time.Second)
	for ; time.Now().Before(timeout); time.Sleep(80 * time.Millisecond) {
		first, err = c.Revision(ctx, conversation, id)
		if err != nil {
			t.Fatal(err)
		}
		if first.Test != "running" {
			break
		}
	}
	if first.Test != "passed" || !strings.Contains(first.Output, "fixture passed") {
		t.Fatalf("test=%s output=%q", first.Test, first.Output)
	}
	replay, err := c.StartTest(ctx, conversation, id, first.Digest, testKey, func(context.Context) bool { return true })
	if err != nil || replay.Test != "passed" {
		t.Fatalf("test replay: %+v %v", replay, err)
	}
	stale, err := c.Prepare(ctx, "owner", conversation, uuid.NewString(), original, patch)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Decide(ctx, conversation, id, "different digest", "accepted"); !errors.Is(err, ErrCodingConflict) {
		t.Fatalf("different patch accepted: %v", err)
	}
	accepted, err := c.Decide(ctx, conversation, id, first.Digest, "accepted")
	if err != nil {
		t.Fatal(err)
	}
	if accepted.Commit == "" || c.repo.receipt(ctx, id) != accepted.Commit {
		t.Fatal("missing durable application receipt")
	}
	if _, err = c.Decide(ctx, conversation, stale.ID, stale.Digest, "accepted"); !errors.Is(err, ErrCodingConflict) {
		t.Fatalf("stale revision accepted: %v", err)
	}
	if current, fileErr := os.ReadFile(filepath.Join(sourceDir, "value.txt")); fileErr != nil || string(current) != "old\n" {
		t.Fatalf("operator working copy changed: %q %v", current, fileErr)
	}
	c.Close()
	reopened, err := OpenCoding(ctx, source, dir, socket, image, command)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	result, err := reopened.Decide(ctx, conversation, id, first.Digest, "accepted")
	if err != nil || result.Commit != accepted.Commit {
		t.Fatalf("accept retry: %s %v", result.Commit, err)
	}
}
