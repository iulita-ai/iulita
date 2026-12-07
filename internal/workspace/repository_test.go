package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceRepositoryReadsOnlyOwnedTrackedText(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Workspace", "GIT_AUTHOR_EMAIL=workspace@example.test", "GIT_COMMITTER_NAME=Workspace", "GIT_COMMITTER_EMAIL=workspace@example.test")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q")
	for path, text := range map[string]string{"source.go": "package demo\n", ".env": "fixture\n", "binary.bin": "\x00\x01", "untracked": "ignored"} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("source.go", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "source.go", ".env", "binary.bin", "link")
	git("-c", "commit.gpgsign=false", "commit", "-qm", "fixture")
	ctx := context.Background()
	repo, err := OpenSourceRepository(ctx, "owner", dir)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := repo.Tree(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(tree.Paths, ","); got != "binary.bin,source.go" {
		t.Fatalf("unexpected paths %s", got)
	}
	if _, err = repo.Tree(ctx, "other"); !errors.Is(err, ErrSourceNotFound) {
		t.Fatal("unowned source accepted", err)
	}
	text, err := repo.File(ctx, "owner", tree.Commit, "source.go")
	if err != nil || text != "package demo\n" {
		t.Fatalf("tracked source mismatch %q %v", text, err)
	}
	for _, path := range []string{"link", ".env", "untracked", "../file"} {
		if _, checkErr := repo.File(ctx, "owner", tree.Commit, path); !errors.Is(checkErr, ErrSourceNotFound) {
			t.Fatalf("unexpected %q result %v", path, checkErr)
		}
	}
	if _, err = repo.File(ctx, "owner", tree.Commit, "binary.bin"); !errors.Is(err, ErrSourceUnsupported) {
		t.Fatal(err)
	}
	patch := "diff --git a/source.go b/source.go\n--- a/source.go\n+++ b/source.go\n@@ -1 +1,2 @@\n package demo\n+// reviewed\n"
	check, err := repo.CheckPatch(ctx, "owner", tree.Commit, patch)
	if err != nil || len(check.Paths) != 1 || check.Paths[0] != "source.go" {
		t.Fatalf("patch check: %+v %v", check, err)
	}
	if content, fileErr := os.ReadFile(filepath.Join(dir, "source.go")); fileErr != nil || string(content) != "package demo\n" {
		t.Fatalf("patch validation modified working tree: %q %v", content, fileErr)
	}
	if _, checkErr := repo.CheckPatch(ctx, "owner", tree.Commit, strings.Replace(patch, " package demo", " package absent", 1)); !errors.Is(checkErr, ErrPatchRejected) {
		t.Fatal("outdated hunk accepted", checkErr)
	}
	git("-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "next")
	if _, err = repo.File(ctx, "owner", tree.Commit, "source.go"); !errors.Is(err, ErrSourceNotFound) {
		t.Fatal("stale revision accepted", err)
	}
}
