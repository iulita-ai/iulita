package workspace

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/iulita-ai/iulita/internal/security"
)

var (
	// ErrSourceNotFound reports a source, revision or path that is unavailable to the caller.
	ErrSourceNotFound = errors.New("coding source unavailable")
	// ErrSourceUnsupported indicates a path or object outside the supported text-file policy.
	ErrSourceUnsupported = errors.New("coding source is not a supported text file")
	objectID             = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
)

const maxSourceFile = 12 << 10

// SourceRepository gives an explicitly configured owner read-only access to
// bounded tracked Git objects. Commands are fixed plumbing operations. The
// working directory, credentials, hooks, and model-generated commands are not
// writable inputs to this adapter.
type SourceRepository struct{ owner, directory, git, name string }

// SourceTree describes the tracked text paths at one repository commit.
type SourceTree struct {
	Name   string   `json:"name"`
	Commit string   `json:"commit"`
	Paths  []string `json:"paths"`
}

// OpenSourceRepository opens a local Git worktree configured by the operator for one owner.
func OpenSourceRepository(ctx context.Context, owner, dir string) (*SourceRepository, error) {
	if owner == "" || !filepath.IsAbs(dir) {
		return nil, ErrSourceNotFound
	}
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return nil, err
	}
	r := &SourceRepository{owner: owner, directory: canonical, git: git, name: filepath.Base(canonical)}
	raw, err := r.run(ctx, 4096, "rev-parse", "--show-toplevel")
	if err != nil || filepath.Clean(strings.TrimSpace(string(raw))) != canonical {
		return nil, ErrSourceNotFound
	}
	return r, nil
}

// Allowed reports whether the account owns the configured source.
func (r *SourceRepository) Allowed(owner string) bool { return r != nil && r.owner == owner }

func (r *SourceRepository) run(ctx context.Context, limit int, args ...string) ([]byte, error) {
	return r.runGit(ctx, limit, "", "", args...)
}

func (r *SourceRepository) runGit(ctx context.Context, limit int, index, input string, args ...string) ([]byte, error) {
	timeout := 4 * time.Second
	if len(args) > 0 && args[0] == "fetch" {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.git, args...) // #nosec G204 G702 -- Fixed Git commands operate on validated arguments and repository objects.
	cmd.Dir = r.directory
	// Git configuration supplied by the process environment must not alter
	// which repository or object directory these reads address.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_TERMINAL_PROMPT=0"}
	if index != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+index)
	}
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if checkErr := cmd.Start(); checkErr != nil {
		return nil, checkErr
	}
	result, readErr := io.ReadAll(io.LimitReader(stdout, int64(limit)+1))
	if closeErr := stdout.Close(); closeErr != nil && readErr == nil {
		readErr = closeErr
	}
	err = cmd.Wait()
	if len(result) > limit {
		return nil, ErrSourceUnsupported
	}
	if readErr != nil || err != nil {
		return nil, ErrSourceNotFound
	}
	return result, nil
}

func (r *SourceRepository) head(ctx context.Context) (string, error) {
	raw, err := r.run(ctx, 128, "rev-parse", "--verify", "HEAD^{commit}")
	id := strings.TrimSpace(string(raw))
	if err != nil || !objectID.MatchString(id) {
		return "", ErrSourceNotFound
	}
	return id, nil
}

func allowedPath(path string) bool {
	if path == "" || len(path) > 512 || !utf8.ValidString(path) || strings.ContainsAny(path, `\:`) || strings.HasPrefix(path, "/") || strings.ContainsFunc(path, unicode.IsControl) {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		lower := strings.ToLower(part)
		if part == "" || part == "." || part == ".." || lower == ".git" || strings.HasPrefix(lower, ".env") || strings.HasSuffix(lower, ".pem") || strings.HasSuffix(lower, ".key") {
			return false
		}
	}
	return true
}

// Tree returns the list of supported tracked paths at the repository head.
func (r *SourceRepository) Tree(ctx context.Context, owner string) (SourceTree, error) {
	if !r.Allowed(owner) {
		return SourceTree{}, ErrSourceNotFound
	}
	revision, err := r.head(ctx)
	if err != nil {
		return SourceTree{}, err
	}
	raw, err := r.run(ctx, 768<<10, "ls-tree", "-r", "-z", "--full-tree", revision)
	if err != nil {
		return SourceTree{}, err
	}
	paths := make([]string, 0)
	for line := range strings.SplitSeq(string(raw), "\x00") {
		info, path, ok := strings.Cut(line, "\t")
		if ok && (strings.HasPrefix(info, "100644 blob ") || strings.HasPrefix(info, "100755 blob ")) && allowedPath(path) {
			paths = append(paths, path)
		}
	}
	return SourceTree{Name: r.name, Commit: revision, Paths: paths}, nil
}

// File reads a bounded tracked text file from the exact selected commit.
func (r *SourceRepository) File(ctx context.Context, owner, commit, path string) (string, error) {
	if !r.Allowed(owner) || !objectID.MatchString(commit) || !allowedPath(path) {
		return "", ErrSourceNotFound
	}
	head, err := r.head(ctx)
	if err != nil || head != commit {
		return "", ErrSourceNotFound
	}
	// Literal pathspecs are essential here. A file name is never a Git option or
	// a pattern, and symlinks, submodules and trees cannot become file context.
	listing, err := r.run(ctx, 1024, "--literal-pathspecs", "ls-tree", "-z", "--full-tree", commit, "--", path)
	if err != nil {
		return "", err
	}
	info, actual, ok := strings.Cut(strings.TrimSuffix(string(listing), "\x00"), "\t")
	if !ok || actual != path || (!strings.HasPrefix(info, "100644 blob ") && !strings.HasPrefix(info, "100755 blob ")) {
		return "", ErrSourceNotFound
	}
	blob := strings.TrimPrefix(strings.TrimPrefix(info, "100644 blob "), "100755 blob ")
	if !objectID.MatchString(blob) {
		return "", ErrSourceNotFound
	}
	sizeBytes, err := r.run(ctx, 32, "cat-file", "-s", blob)
	size, parseErr := strconv.Atoi(strings.TrimSpace(string(sizeBytes)))
	if err != nil || parseErr != nil || size < 0 || size > maxSourceFile {
		return "", ErrSourceUnsupported
	}
	data, err := r.run(ctx, maxSourceFile, "cat-file", "blob", blob)
	if err != nil {
		return "", err
	}
	if len(data) != size || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		return "", ErrSourceUnsupported
	}
	return security.RedactSensitiveText(string(data)), nil
}

// ErrPatchRejected reports an unsupported patch or a patch that fails validation.
var ErrPatchRejected = errors.New("patch does not pass validation")

// PatchCheck describes the base and complete path list of a validated patch.
type PatchCheck struct {
	Commit string   `json:"commit"`
	Paths  []string `json:"paths"`
}

const maxPatch = 60 << 10

// CheckPatch verifies an explicit user-selected text patch against the pinned
// commit using a private scratch index. No worktree or Git ref is modified.
func (r *SourceRepository) CheckPatch(ctx context.Context, owner, commit, patch string) (PatchCheck, error) {
	if !r.Allowed(owner) || !objectID.MatchString(commit) {
		return PatchCheck{}, ErrSourceNotFound
	}
	head, err := r.head(ctx)
	if err != nil || head != commit {
		return PatchCheck{}, ErrSourceNotFound
	}
	if patch == "" || len(patch) > maxPatch || !utf8.ValidString(patch) || strings.ContainsRune(patch, 0) {
		return PatchCheck{}, ErrSourceUnsupported
	}
	for line := range strings.SplitSeq(patch, "\n") {
		if line == "GIT binary patch" || strings.HasPrefix(line, "Binary files ") ||
			strings.HasSuffix(line, " 120000") || strings.HasSuffix(line, " 160000") {
			return PatchCheck{}, ErrSourceUnsupported
		}
	}
	temp, err := os.MkdirTemp("", "iulita-workspace-index-")
	if err != nil {
		return PatchCheck{}, err
	}
	defer os.RemoveAll(temp) //nolint:errcheck // The directory was created here and contains a scratch Git index.
	index := filepath.Join(temp, "index")
	manifest, err := r.runGit(ctx, maxPatch, index, patch, "apply", "--numstat", "-z")
	if err != nil {
		return PatchCheck{}, ErrPatchRejected
	}
	paths, err := patchPaths(string(manifest))
	if err != nil {
		return PatchCheck{}, err
	}
	if _, err = r.runGit(ctx, 4096, index, "", "read-tree", commit); err != nil {
		return PatchCheck{}, ErrPatchRejected
	}
	if _, err = r.runGit(ctx, 4096, index, patch, "apply", "--cached", "--check", "--whitespace=error", "-"); err != nil {
		return PatchCheck{}, ErrPatchRejected
	}
	return PatchCheck{Commit: commit, Paths: paths}, nil
}

// --numstat -z records additions, deletions and a literal path. Renames have
// an empty path followed by two NUL-terminated paths.
func patchPaths(manifest string) ([]string, error) {
	values := strings.Split(strings.TrimSuffix(manifest, "\x00"), "\x00")
	paths := make([]string, 0)
	for i := 0; i < len(values); i++ {
		data := strings.SplitN(values[i], "\t", 3)
		if len(data) != 3 || data[0] == "-" || data[1] == "-" {
			return nil, ErrSourceUnsupported
		}
		current := []string{data[2]}
		if data[2] == "" {
			if i+2 >= len(values) {
				return nil, ErrPatchRejected
			}
			current = values[i+1 : i+3]
			i += 2
		}
		for _, path := range current {
			if !allowedPath(path) {
				return nil, ErrSourceUnsupported
			}
			paths = append(paths, path)
		}
	}
	if len(paths) == 0 {
		return nil, ErrPatchRejected
	}
	return paths, nil
}
