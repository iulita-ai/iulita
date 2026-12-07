package workspace

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
)

// RegisteredRepositoryConfig describes a source and an operator-approved test command.
type RegisteredRepositoryConfig struct {
	ID, Label, Owner, Root string
	Test                   []string
}

// RepositoryOption contains the public label and identifier of an authorized repository.
type RepositoryOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type registeredRepository struct {
	RepositoryOption
	binding string
	coding  *Coding
}

var repositoryID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// OpenRepositories runs once before serving requests. Each configured source
// gets a separate managed repository and revision store, bound to its owner.
func (s *Service) OpenRepositories(ctx context.Context, storagePath, socket, image string, configs []RegisteredRepositoryConfig) error {
	if len(configs) == 0 {
		return nil
	}
	if len(configs) > 24 {
		return ErrCodingCapacity
	}
	entries := make(map[string]registeredRepository, len(configs))
	var failures []string
	defer func() { s.repositories = entries }()
	seen := make(map[string]bool)
	for _, config := range configs {
		if !repositoryID.MatchString(config.ID) || seen[config.ID] {
			return fmt.Errorf("invalid or duplicate workspace repository ID")
		}
		seen[config.ID] = true
	}
	for _, config := range configs {
		owner, err := uuid.Parse(config.Owner)
		if err != nil || owner.String() != config.Owner {
			failures = append(failures, config.ID)
			continue
		}
		source, err := OpenSourceRepository(ctx, config.Owner, config.Root)
		if err != nil {
			failures = append(failures, config.ID)
			continue
		}
		label := strings.TrimSpace(config.Label)
		if label == "" {
			label = source.name
		}
		if len(label) > 150 || !utf8.ValidString(label) {
			failures = append(failures, config.ID)
			continue
		}
		binding := codingDigest(config.Owner + "\x00" + source.directory)
		coding, err := OpenCoding(ctx, source, storagePath+".coding-"+config.ID+"-"+binding[:24], socket, image, config.Test)
		if err != nil {
			failures = append(failures, config.ID)
			continue
		}
		entries[config.ID] = registeredRepository{RepositoryOption{ID: config.ID, Label: label}, binding, coding}
	}
	if len(failures) > 0 {
		return fmt.Errorf("workspace repositories unavailable: %s", strings.Join(failures, ", "))
	}
	return nil
}

// Repositories lists the repositories configured for the current owner.
func (s *Service) Repositories(owner string) []RepositoryOption {
	items := make([]RepositoryOption, 0)
	for _, item := range s.repositories {
		if item.coding.Allowed(owner) {
			items = append(items, item.RepositoryOption)
		}
	}
	slices.SortFunc(items, func(a, b RepositoryOption) int { return strings.Compare(a.ID, b.ID) })
	return items
}

// CodingSelection returns the current repository selection after checking its configured binding.
func (s *Service) CodingSelection(ctx context.Context, owner, chat string) (string, error) {
	id, binding, err := s.Repo.BrowserRepositorySelection(ctx, owner, chat)
	if err != nil || id == "" {
		return "", err
	}
	item := s.repositories[id]
	if item.binding != binding || !item.coding.Allowed(owner) {
		return "", nil
	}
	return id, nil
}

// SelectCoding stores the owner's selection for a published account-memory chat.
func (s *Service) SelectCoding(ctx context.Context, owner, chat, id string) error {
	item := s.repositories[id]
	if !item.coding.Allowed(owner) {
		return conversations.ErrNotFound
	}
	return s.Repo.SelectBrowserRepository(ctx, owner, chat, id, item.binding)
}

// SelectedCoding returns the executor for the currently selected and authorized source.
func (s *Service) SelectedCoding(ctx context.Context, owner, chat, id string) (*Coding, error) {
	selection, err := s.CodingSelection(ctx, owner, chat)
	if err != nil {
		return nil, err
	}
	if selection == "" || selection != id {
		return nil, conversations.ErrNotFound
	}
	return s.repositories[id].coding, nil
}
