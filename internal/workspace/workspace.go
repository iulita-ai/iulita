// Package workspace adapts the durable conversation runtime to the web cabinet.
// Its database holds browser conversations only. Account credentials remain in
// the dashboard store, which is consulted again before model or tool dispatch.
package workspace

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/mobile/browseroauth"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/mobile/engine"
	"github.com/iulita-ai/iulita/internal/mobile/publictools"
	"github.com/iulita-ai/iulita/internal/mobile/securetoken"
	"github.com/iulita-ai/iulita/internal/mobile/sqlitedb"
	"github.com/iulita-ai/iulita/internal/security"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/askuser"
)

const principal = "dashboard-web"

// Service adapts the durable conversation runtime to the authenticated dashboard.
type Service struct {
	repositories map[string]registeredRepository
	progressMu   sync.RWMutex
	progress     map[conversations.Fence]LiveProgress
	changes      ownerChanges
	views        atomic.Pointer[ViewVerifier]
	previews     sync.Map

	Repo     *conversations.Repository
	engine   *engine.Engine
	models   llm.ProfileInvoker
	catalog  engine.Catalog
	registry *skill.Registry
}

// Open initializes a private browser database and the workspace execution runtime.
func Open(ctx context.Context, path string, accounts browseroauth.UserReader, models llm.ProfileInvoker, registry *skill.Registry, system string) (*Service, error) {
	// Reserve the DB with private permissions before SQLite creates any data.
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		file, createErr := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- This path comes from the operator storage configuration.
		if createErr != nil {
			return nil, createErr
		}
		if closeErr := file.Close(); closeErr != nil {
			return nil, closeErr
		}
	case err != nil:
		return nil, err
	case !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0:
		return nil, errors.New("workspace database must be a private regular file")
	}
	db, err := sqlitedb.Open(ctx, path, false)
	if err != nil {
		return nil, err
	}
	// The reused runtime needs owner foreign keys and an account stamp. This
	// relation contains no passwords. The real account is the authority boundary.
	_, err = db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS users (
   id TEXT PRIMARY KEY, password_hash TEXT NOT NULL DEFAULT '',
   disabled INTEGER NOT NULL DEFAULT 0, must_change_pass INTEGER NOT NULL DEFAULT 0,
   security_epoch INTEGER NOT NULL
 )`)
	closeErr := db.Close()
	if err != nil || closeErr != nil {
		return nil, errors.Join(err, closeErr)
	}
	key := make([]byte, 32)
	if _, err = rand.Read(key); err != nil {
		return nil, err
	}
	signer, err := securetoken.New(key)
	if err != nil {
		return nil, err
	}
	repo, err := conversations.OpenExisting(ctx, path, signer)
	if err != nil {
		return nil, err
	}
	if err = repo.EnableBrowserDrafts(ctx); err != nil {
		return nil, errors.Join(err, repo.Close())
	}
	runner, err := engine.New(repo, engine.Models(models), system, nil)
	if err != nil {
		return nil, errors.Join(err, repo.Close())
	}
	catalog := func(context.Context, string) ([]engine.Tool, error) {
		if registry == nil {
			return nil, nil
		}
		tools := publictools.Tools(registry)
		tools = append(tools, remoteTools(registry)...)
		if registered, enabled := registry.Get("ask_user"); enabled {
			if ask, ok := registered.(*askuser.Skill); ok {
				tools = append(tools, engine.Tool{
					Definition: llm.ToolDefinition{Name: ask.Name(), Description: ask.Description(), InputSchema: ask.InputSchema()},
					Effect:     "read", Revision: ask.NativePolicy().Revision, Isolated: true, InteractiveOnly: true,
					RequiredScopes: []string{"chats:write"},
					Execute: func(ctx context.Context, _ conversations.Fence, in json.RawMessage) (string, error) {
						current, enabled := registry.Get(ask.Name())
						if !enabled || current != ask {
							return "", engine.Rejection{}
						}
						return ask.Execute(ctx, in)
					},
				})
			}
		}
		if writer, ok := accounts.(workspaceFactWriter); ok {
			if tool, enabled := rememberBrowserTool(registry, writer); enabled {
				tools = append(tools, tool)
			}
		}
		return tools, nil
	}
	runner.Browser = true
	runner.Catalog = catalog
	if registry != nil {
		runner.BrowserInstructions = registry.BrowserInstructions
	}
	runner.AccountMemory = browseroauth.PasswordAccounts{Users: accounts}
	runner.PersonalProfile = (browseroauth.PasswordAccounts{Users: accounts}).ConfigurePersonalProfile("workspace", repo.ReadProfileSource, repo.ProfileHistory)

	runner.VerifyAuthority = func(ctx context.Context, authority engine.Authority) error {
		if authority.PrincipalType != principal || authority.OwnerID == "" || authority.OwnerEpoch == 0 || authority.FamilyID == "" ||
			time.Now().Unix() >= authority.AuthTime {
			return conversations.ErrFenced
		}
		user, err := accounts.GetUser(ctx, authority.OwnerID)
		if err != nil {
			return err
		}
		if user == nil || user.Disabled || user.MustChangePass || user.SecurityEpoch != authority.OwnerEpoch {
			return conversations.ErrFenced
		}
		revoked, err := repo.BrowserSessionRevoked(ctx, authority.OwnerID, authority.FamilyID)
		if err != nil {
			return err
		}
		if revoked {
			return conversations.ErrFenced
		}
		return nil
	}
	service := &Service{Repo: repo, engine: runner, models: models, catalog: catalog, registry: registry, progress: make(map[conversations.Fence]LiveProgress)}
	runner.Progress = service.setProgress
	runner.VerifyBrowserView = func(a engine.Authority, f conversations.Fence) bool {
		return a.OwnerID == f.OwnerID && service.VerifiedView(a.OwnerID, a.FamilyID, a.DeviceID, f.ConversationID, f.Generation)
	}
	runner.ShowBrowserPrompt = service.showBrowserPrompt
	repo.SetBrowserChangeHook(service.changes.notify)
	return service, nil
}

// Close stops repository executors and closes the conversation store.
func (s *Service) Close() error {
	for _, entry := range s.repositories {
		entry.coding.Close()
	}
	return s.Repo.Close()
}

// Run runs the workspace turn dispatcher until the context is cancelled.
func (s *Service) Run(ctx context.Context) error { return s.engine.Run(ctx) }

// Profiles lists the model profiles available to the workspace.
func (s *Service) Profiles() []llm.AvailableProfile {
	return s.models.AcquireProfileSnapshot().AvailableProfiles()
}

// DefaultProfile selects the routing policy's everyday profile or another available profile.
func (s *Service) DefaultProfile() string {
	if binding, err := s.models.AcquireProfileSnapshot().ResolveOperation("everyday"); err == nil {
		return binding.Profile.ID
	}
	profiles := s.Profiles()
	if len(profiles) > 0 {
		return profiles[0].ID
	}
	return ""
}

// Authority constructs a browser turn's execution identity from an authenticated account and view.
func Authority(user *domain.User, until time.Time, session, view string) engine.Authority {
	if view == "" {
		view = session
	}
	return engine.Authority{PrincipalType: principal, OwnerID: user.ID, DeviceID: view, FamilyID: session, OwnerEpoch: user.SecurityEpoch, AuthTime: until.Unix(), Scopes: []string{"chats:write"}}
}

// Admit submits a browser turn to the durable queue.
func (s *Service) Admit(ctx context.Context, user *domain.User, until time.Time, session, id, view string, in conversations.Input) (conversations.Turn, bool, error) {
	authority := Authority(user, until, session, view)
	return s.engine.Accept(engine.WithWorkspaceTurn(engine.WithAuthority(ctx, authority)), user.ID, id, in)
}

// Capability describes a tool or instruction that a browser turn may request.
type Capability struct {
	Kind               string `json:"kind"`
	ID                 string `json:"id"`
	Description        string `json:"description"`
	RequiresFullAccess bool   `json:"requires_full_access,omitempty"`
}

// Capabilities lists the tools and instructions available to the owner.
func (s *Service) Capabilities(ctx context.Context, owner string) ([]Capability, error) {
	tools, err := s.catalog(ctx, owner)
	capabilities := make([]Capability, 0, len(tools))
	for i := range tools {
		definition := &tools[i].Definition
		capabilities = append(capabilities, Capability{Kind: "tool", ID: definition.Name, Description: definition.Description, RequiresFullAccess: tools[i].RequiresFullAccess})
	}
	if s.registry != nil {
		for _, item := range s.registry.BrowserInstructions() {
			capabilities = append(capabilities, Capability{Kind: "instruction", ID: item.ID, Description: item.Description})
		}
	}
	return capabilities, err
}

// LiveProgress describes transient progress visible while a browser turn is running.
type LiveProgress struct {
	Text  string `json:"text"`
	Skill string `json:"skill"`
}

func (s *Service) setProgress(f conversations.Fence, event engine.Progress) {
	defer s.changes.notify(f.OwnerID)
	s.progressMu.Lock()
	defer s.progressMu.Unlock()
	if event.Done {
		delete(s.progress, f)
		return
	}
	current := s.progress[f]
	if event.Reset {
		current = LiveProgress{Skill: event.Skill}
	}
	if len(current.Text)+len(event.Chunk) <= 32<<10 && utf8.ValidString(event.Chunk) {
		current.Text += event.Chunk
	}
	s.progress[f] = current
}

// Progress returns the transient progress for one owned turn.
func (s *Service) Progress(owner, id, turn string) LiveProgress {
	s.progressMu.RLock()
	defer s.progressMu.RUnlock()
	for fence, progress := range s.progress {
		if fence.OwnerID == owner && fence.ConversationID == id && fence.TurnID == turn {
			progress.Text = security.RedactSensitiveText(progress.Text)
			return progress
		}
	}
	return LiveProgress{}
}
