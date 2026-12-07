package workspace

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	// ErrCodingConflict reports that a reviewed revision or its target no longer matches the request.
	ErrCodingConflict = errors.New("coding revision or target changed")
	// ErrCodingCapacity reports that the configured revision or test capacity was reached.
	ErrCodingCapacity = errors.New("coding capacity reached")
	// ErrCodingUnavailable reports that dependencies or private state prevent coding execution.
	ErrCodingUnavailable = errors.New("coding executor unavailable")
)

const (
	codingBranch     = "refs/heads/workspace"
	maxCodingArchive = 32 << 20
)

// A private bare repository keeps the dashboard's writes separate from any
// checked-out branch, hooks, worktree files, and operator Git configuration.
func openCodingRepository(ctx context.Context, source *SourceRepository, directory string) (*SourceRepository, error) {
	repo := &SourceRepository{owner: source.owner, directory: directory, git: source.git, name: source.name}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, err
	}
	if _, err := repo.run(ctx, 32, "rev-parse", "--is-bare-repository"); err != nil {
		if _, err = repo.run(ctx, 4096, "init", "--bare", "--initial-branch=workspace", "--template="); err != nil {
			return nil, err
		}
	}
	if _, err := repo.head(ctx); err != nil {
		base, err := source.head(ctx)
		if err != nil {
			return nil, err
		}
		if _, err = repo.run(ctx, 4096, "fetch", "--no-tags", "--no-write-fetch-head", "--", source.directory, base); err != nil {
			return nil, err
		}
		if _, err = repo.run(ctx, 4096, "update-ref", codingBranch, base, strings.Repeat("0", len(base))); err != nil {
			return nil, err
		}
	}
	return repo, nil
}

func codingDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func (r *SourceRepository) buildCodingTree(ctx context.Context, owner, base, patch string) (string, error) {
	if _, err := r.CheckPatch(ctx, owner, base, patch); err != nil {
		return "", err
	}
	temp, err := os.MkdirTemp("", "iulita-coding-index-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(temp) //nolint:errcheck // Cleanup must preserve the operation result.
	index := filepath.Join(temp, "index")
	if _, err = r.runGit(ctx, 4096, index, "", "read-tree", base); err != nil {
		return "", err
	}
	if _, err = r.runGit(ctx, 4096, index, patch, "apply", "--cached", "--whitespace=error", "-"); err != nil {
		return "", ErrPatchRejected
	}
	data, err := r.runGit(ctx, 128, index, "", "write-tree")
	tree := strings.TrimSpace(string(data))
	if err != nil || !objectID.MatchString(tree) {
		return "", ErrPatchRejected
	}
	return tree, nil
}

func (r *SourceRepository) codingArchive(ctx context.Context, tree string) ([]byte, error) {
	if !objectID.MatchString(tree) {
		return nil, ErrPatchRejected
	}
	raw, err := r.run(ctx, 2<<20, "ls-tree", "-r", "-z", "--full-tree", tree)
	if err != nil {
		return nil, err
	}
	type item struct {
		path, oid string
		mode      int64
	}
	var files []item
	var input strings.Builder
	for record := range strings.SplitSeq(string(raw), "\x00") {
		meta, path, ok := strings.Cut(record, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 || fields[1] != "blob" || !objectID.MatchString(fields[2]) || !allowedPath(path) {
			continue
		}
		mode := int64(0o644)
		switch fields[0] {
		case "100644":
		case "100755":
			mode = 0o755
		default:
			continue
		}
		files = append(files, item{path, fields[2], mode})
		if len(files) > 10000 {
			return nil, ErrSourceUnsupported
		}
		input.WriteString(fields[2] + "\n")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.git, "cat-file", "--batch") // #nosec G204 G702 -- Git uses fixed plumbing arguments and validated blob IDs on stdin.
	cmd.Dir = r.directory
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1"}
	cmd.Stdin = strings.NewReader(input.String())
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if checkErr := cmd.Start(); checkErr != nil {
		return nil, checkErr
	}
	waited := false
	defer func() {
		if !waited {
			cancel()
			_ = cmd.Wait() //nolint:errcheck // Reap the cancelled child without masking the original error.
		}
	}()
	var out bytes.Buffer
	writer := tar.NewWriter(&out)
	reader := bufio.NewReader(stdout)
	for _, file := range files {
		header, checkErr := reader.ReadSlice('\n')
		if checkErr != nil {
			return nil, checkErr
		}
		fields := strings.Fields(string(header))
		if len(fields) != 3 || fields[0] != file.oid || fields[1] != "blob" {
			return nil, ErrSourceUnsupported
		}
		size, checkErr := strconv.ParseInt(fields[2], 10, 64)
		if checkErr != nil || size < 0 || size+int64(out.Len())+2048 > maxCodingArchive {
			return nil, ErrSourceUnsupported
		}
		tarHeader := &tar.Header{Name: file.path, Mode: file.mode, Typeflag: tar.TypeReg, Size: size}
		if headerErr := writer.WriteHeader(tarHeader); headerErr != nil {
			return nil, headerErr
		}
		if _, checkErr = io.CopyN(writer, reader, size); checkErr != nil {
			return nil, checkErr
		}
		separator, checkErr := reader.ReadByte()
		if checkErr != nil || separator != '\n' {
			return nil, ErrSourceUnsupported
		}
	}
	err = cmd.Wait()
	waited = true
	if err != nil {
		return nil, err
	}
	if closeErr := writer.Close(); closeErr != nil {
		return nil, closeErr
	}
	return out.Bytes(), nil
}

func codingReceipt(id string) string {
	return "refs/iulita/coding-receipts/" + id
}

func (r *SourceRepository) receipt(ctx context.Context, id string) string {
	if uu, err := uuid.Parse(id); err != nil || uu.String() != id {
		return ""
	}
	raw, err := r.run(ctx, 128, "rev-parse", "--verify", codingReceipt(id)+"^{commit}")
	if err != nil {
		return ""
	}
	commit := strings.TrimSpace(string(raw))
	if !objectID.MatchString(commit) {
		return ""
	}
	return commit
}

func (r *SourceRepository) codingCommit(ctx context.Context, tree, base string) (string, error) {
	cmd := exec.CommandContext(ctx, r.git, "-c", "core.hooksPath=/dev/null", "commit-tree", tree, "-p", base, "-m", "Apply reviewed workspace patch") // #nosec G204 G702 -- The helper invokes Git with fixed plumbing arguments in the managed repository.
	cmd.Dir = r.directory
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=Iulita Workspace", "GIT_AUTHOR_EMAIL=workspace@localhost", "GIT_COMMITTER_NAME=Iulita Workspace", "GIT_COMMITTER_EMAIL=workspace@localhost"}
	result, err := cmd.Output()
	commit := strings.TrimSpace(string(result))
	if err != nil || !objectID.MatchString(commit) {
		return "", ErrCodingUnavailable
	}
	return commit, nil
}

func (r *SourceRepository) applyCodingCommit(ctx context.Context, id, base, commit string) error {
	if _, err := uuid.Parse(id); err != nil || !objectID.MatchString(base) || !objectID.MatchString(commit) {
		return ErrPatchRejected
	}
	input := fmt.Sprintf("start\nupdate %s %s %s\ncreate %s %s\nprepare\ncommit\n", codingBranch, commit, base, codingReceipt(id), commit)
	if _, err := r.runGit(ctx, 1024, "", input, "-c", "core.hooksPath=/dev/null", "update-ref", "--stdin"); err != nil {
		if r.receipt(ctx, id) == commit {
			return nil
		}
		if head, headErr := r.head(ctx); headErr == nil && head != base {
			return ErrCodingConflict
		}
		return ErrCodingUnavailable
	}
	return nil
}
