package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/security"
)

const maxCodingLog = 16 << 10

var codingImage = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// CodingRevision identifies an immutable diff and tracks its test and application state.
type CodingRevision struct {
	ID            string    `json:"id"`
	Conversation  string    `json:"conversation"`
	Base          string    `json:"base"`
	Tree          string    `json:"tree"`
	Diff          string    `json:"diff"`
	InputDigest   string    `json:"input_digest"`
	TestOperation string    `json:"test_operation,omitempty"`
	Digest        string    `json:"digest"`
	Paths         []string  `json:"paths"`
	Test          string    `json:"test"`
	Output        string    `json:"output,omitempty"`
	Decision      string    `json:"decision,omitempty"`
	Commit        string    `json:"commit,omitempty"`
	Updated       time.Time `json:"updated_at"`
}

// Coding owns one managed Git repository and its bounded Docker test executor.
type Coding struct {
	repo                       *SourceRepository
	dir, docker, socket, image string
	command                    []string
	mu                         sync.Mutex
	state                      map[string]CodingRevision
	cancel                     context.CancelFunc
	active                     string
	wait                       sync.WaitGroup
}

// OpenCoding opens the private working store and recovers interrupted tests.
func OpenCoding(ctx context.Context, source *SourceRepository, dir, socket, image string, command []string) (*Coding, error) {
	if source == nil || !filepath.IsAbs(dir) || !filepath.IsAbs(socket) || !codingImage.MatchString(image) ||
		len(command) == 0 || !strings.HasPrefix(command[0], "/") {
		return nil, ErrCodingUnavailable
	}
	docker, err := exec.LookPath("docker")
	if err != nil {
		return nil, err
	}
	stat, err := os.Stat(socket) // #nosec G703 -- The Docker socket is an absolute operator-configured path.
	if err != nil || stat.Mode()&os.ModeSocket == 0 {
		return nil, ErrCodingUnavailable
	}
	if err = os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return nil, ErrCodingUnavailable
	}
	worker := &Coding{dir: dir, docker: docker, socket: socket, image: image, command: append([]string(nil), command...), state: make(map[string]CodingRevision)}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	if checkErr := worker.dockerCommand(ctx, "image", "inspect", image).Run(); checkErr != nil {
		return nil, ErrCodingUnavailable
	}
	worker.repo, err = openCodingRepository(ctx, source, filepath.Join(dir, "repository.git"))
	if err != nil {
		return nil, err
	}
	items, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, entry := range items {
		id := strings.TrimSuffix(entry.Name(), ".json")
		if _, err := uuid.Parse(id); err != nil || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if !entry.Type().IsRegular() {
			return nil, ErrCodingUnavailable
		}
		payload, err := os.ReadFile(filepath.Join(dir, entry.Name())) // #nosec G304 -- Entries are regular UUID files in the private managed state directory.
		var revision CodingRevision
		if err != nil || json.Unmarshal(payload, &revision) != nil || revision.ID != id {
			return nil, ErrCodingUnavailable
		}
		if revision.Test == "running" {
			worker.removeContainer(id)
			revision.Test = "interrupted"
			if err := worker.save(revision); err != nil {
				return nil, err
			}
		}
		worker.state[id] = revision
	}
	return worker, nil
}

// Source returns the managed Git source exposed to the workspace.
func (c *Coding) Source() *SourceRepository { return c.repo }

// Allowed reports whether the account owns the configured source.
func (c *Coding) Allowed(owner string) bool { return c != nil && c.repo.Allowed(owner) }

func (c *Coding) save(revision CodingRevision) error {
	revision.Updated = time.Now().UTC()
	data, err := json.Marshal(revision)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(c.dir, "write-revision-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name()) //nolint:errcheck // Cleanup must preserve the operation result.
	_, writeErr := file.Write(data)
	if closeErr := errors.Join(writeErr, file.Sync(), file.Close()); closeErr != nil {
		return closeErr
	}
	if renameErr := os.Rename(file.Name(), filepath.Join(c.dir, revision.ID+".json")); renameErr != nil { // #nosec G703 -- Revision IDs are validated UUIDs from the private revision store.
		return renameErr
	}
	dir, err := os.Open(c.dir) // #nosec G703 -- The private state directory is configured and checked at startup.
	if err != nil {
		return err
	}
	if closeErr := errors.Join(dir.Sync(), dir.Close()); closeErr != nil {
		return closeErr
	}
	c.state[revision.ID] = revision
	return nil
}

func (c *Coding) get(conversation, id string) (CodingRevision, error) {
	revision, ok := c.state[id]
	if !ok || revision.Conversation != conversation {
		return CodingRevision{}, ErrSourceNotFound
	}
	return revision, nil
}

// Revision reads the immutable revision and reconciles a committed application receipt.
func (c *Coding) Revision(ctx context.Context, conversation, id string) (CodingRevision, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	revision, err := c.get(conversation, id)
	if err != nil || revision.Decision != "applying" {
		return revision, err
	}
	if c.repo.receipt(ctx, id) == revision.Commit {
		revision.Decision = "accepted"
		return revision, c.save(revision)
	}
	return revision, nil
}

// Prepare validates a proposed patch against its exact base and saves the canonical diff.
func (c *Coding) Prepare(ctx context.Context, owner, conversation, id, base, patch string) (CodingRevision, error) {
	if uid, err := uuid.Parse(id); err != nil || uid.String() != id {
		return CodingRevision{}, ErrPatchRejected
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, exists := c.state[id]; exists {
		if old.Conversation != conversation || old.Base != base || old.InputDigest != codingDigest(patch) {
			return CodingRevision{}, ErrCodingConflict
		}
		return old, nil
	}
	if len(c.state) >= 300 {
		return CodingRevision{}, ErrCodingCapacity
	}
	tree, err := c.repo.buildCodingTree(ctx, owner, base, patch)
	if err != nil {
		return CodingRevision{}, err
	}
	diff, err := c.repo.run(ctx, maxPatch, "diff", "--no-ext-diff", "--no-textconv", "--full-index", "--no-color", "--binary", base, tree, "--")
	if err != nil {
		return CodingRevision{}, err
	}
	check, err := c.repo.CheckPatch(ctx, owner, base, string(diff))
	if err != nil {
		return CodingRevision{}, err
	}
	revision := CodingRevision{ID: strings.Clone(id), Conversation: strings.Clone(conversation), Base: base, Tree: tree, Diff: string(diff), Digest: codingDigest(string(diff)), InputDigest: codingDigest(patch), Paths: check.Paths, Test: "untested"}
	return revision, c.save(revision)
}

func (r *SourceRepository) headMatches(ctx context.Context, base string) bool {
	head, err := r.head(ctx)
	return err == nil && head == base
}

// StartTest admits one test of the reviewed revision while the caller remains authorized.
func (c *Coding) StartTest(ctx context.Context, conversation, id, digest, operation string, verify func(context.Context) bool) (CodingRevision, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	revision, err := c.get(conversation, id)
	if err != nil {
		return revision, err
	}
	if revision.Digest != digest || revision.Decision != "" || !c.repo.headMatches(ctx, revision.Base) {
		return revision, ErrCodingConflict
	}
	operationID, parseErr := uuid.Parse(operation)
	if parseErr != nil || operationID.String() != operation {
		return revision, ErrPatchRejected
	}
	if revision.TestOperation == operation {
		return revision, nil
	}
	if revision.Test == "running" {
		return revision, ErrCodingCapacity
	}
	if c.active != "" {
		return revision, ErrCodingCapacity
	}
	revision.Test, revision.Output, revision.TestOperation = "running", "", strings.Clone(operation)
	if operationErr := c.save(revision); operationErr != nil {
		return revision, operationErr
	}
	workerCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	c.cancel, c.active = cancel, id
	c.wait.Add(1)
	go c.test(workerCtx, cancel, revision, verify)
	return revision, nil
}

// CancelTest requests cancellation of the running test for this conversation and revision.
func (c *Coding) CancelTest(conversation, id string) (CodingRevision, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	revision, err := c.get(conversation, id)
	if err == nil && c.active == id {
		c.cancel()
	}
	return revision, err
}

// Decide records rejection or applies the exact reviewed revision to the managed branch.
func (c *Coding) Decide(ctx context.Context, conversation, id, digest, decision string) (CodingRevision, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	revision, err := c.get(conversation, id)
	if err != nil {
		return revision, err
	}
	if revision.Digest != digest || revision.Test == "running" || (decision != "accepted" && decision != "rejected") {
		return revision, ErrCodingConflict
	}
	if revision.Decision == decision {
		return revision, nil
	}
	if decision == "rejected" && revision.Decision == "" {
		revision.Decision = decision
		return revision, c.save(revision)
	}
	if decision != "accepted" || (revision.Decision != "" && revision.Decision != "applying") {
		return revision, ErrCodingConflict
	}
	if revision.Decision == "applying" && c.repo.receipt(ctx, id) == revision.Commit {
		revision.Decision = "accepted"
		return revision, c.save(revision)
	}
	if !c.repo.headMatches(ctx, revision.Base) {
		return revision, ErrCodingConflict
	}
	if revision.Commit == "" {
		revision.Commit, err = c.repo.codingCommit(ctx, revision.Tree, revision.Base)
		if err != nil {
			return revision, err
		}
		revision.Decision = "applying"
		if operationErr := c.save(revision); operationErr != nil {
			return revision, operationErr
		}
	}
	if operationErr := c.repo.applyCodingCommit(ctx, id, revision.Base, revision.Commit); operationErr != nil {
		return revision, operationErr
	}
	revision.Decision = "accepted"
	return revision, c.save(revision)
}

// Close stops the running test and waits for container cleanup.
func (c *Coding) Close() {
	c.mu.Lock()
	if c.cancel != nil {
		c.cancel()
	}
	c.mu.Unlock()
	c.wait.Wait()
}

func (c *Coding) dockerCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.docker, append([]string{"--host", "unix://" + c.socket}, args...)...) // #nosec G204 G702 -- The executable, socket and test command come from trusted operator configuration.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "DOCKER_CONFIG=" + c.dir}
	return cmd
}

func (c *Coding) removeContainer(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_ = c.dockerCommand(ctx, "rm", "-f", "iulita-coding-"+id).Run() //nolint:errcheck // Docker may have already removed the container.
}

func (c *Coding) test(ctx context.Context, cancel context.CancelFunc, revision CodingRevision, verify func(context.Context) bool) {
	defer c.wait.Done()
	defer cancel()
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !verify(ctx) {
					cancel()
					return
				}
			}
		}
	}()
	revision.Test, revision.Output = c.runTest(ctx, revision, verify)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.active, c.cancel = "", nil
	// A persisted "running" record remains recoverable if saving the outcome fails.
	_ = c.save(revision) //nolint:errcheck // Restart reconciles the previously persisted running state.
}

func (c *Coding) runTest(ctx context.Context, revision CodingRevision, verify func(context.Context) bool) (state, logText string) {
	if !verify(ctx) {
		return "cancelled", ""
	}
	archive, err := c.repo.codingArchive(ctx, revision.Tree)
	if err != nil {
		return "unavailable", ""
	}
	name := "iulita-coding-" + revision.ID
	args := make([]string, 0, 24+len(c.command))
	args = append(args, "run", "--rm", "-i", "--name", name, "--pull=never", "--network=none", "--read-only", "--cap-drop=ALL",
		"--security-opt=no-new-privileges", "--user=65534:65534", "--pids-limit=64", "--memory=512m", "--memory-swap=512m",
		"--cpus=1", "--log-driver=none", "--tmpfs=/work:rw,nosuid,nodev,size=128m,mode=1777",
		"--tmpfs=/tmp:rw,noexec,nosuid,nodev,size=32m,mode=1777", "--env=HOME=/tmp", "--entrypoint=/bin/sh", c.image,
		"-c", `tar -xf - -C /work && cd /work && exec "$@"`, "iulita-tests")
	// The command and image come exclusively from operator configuration.
	cmd := c.dockerCommand(ctx, append(args, c.command...)...)
	cmd.Stdin = bytes.NewReader(archive)
	output := &boundedCodingLog{}
	cmd.Stdout, cmd.Stderr = output, output
	defer c.removeContainer(revision.ID)
	err = cmd.Run()
	text := security.RedactSensitiveText(strings.ToValidUTF8(string(output.text), "\uFFFD"))
	if output.truncated {
		text += "\n[output truncated]"
	}
	switch {
	case ctx.Err() == context.Canceled:
		return "cancelled", text
	case ctx.Err() != nil:
		return "timed_out", text
	case err == nil:
		return "passed", text
	default:
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() != 125 && exit.ExitCode() != 126 && exit.ExitCode() != 127 {
			return "failed", text
		}
		return "unavailable", text
	}
}

type boundedCodingLog struct {
	text      []byte
	truncated bool
}

var _ io.Writer = (*boundedCodingLog)(nil)

func (b *boundedCodingLog) Write(data []byte) (int, error) {
	available := min(len(data), maxCodingLog-len(b.text))
	b.text = append(b.text, data[:available]...)
	b.truncated = b.truncated || available < len(data)
	return len(data), nil
}
