package diagnostics

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
)

type cursorEnvelope struct {
	Version   int       `json:"version"`
	Scope     Scope     `json:"scope"`
	RootID    string    `json:"root_id,omitempty"`
	Before    time.Time `json:"before"`
	After     time.Time `json:"after"`
	AttemptID string    `json:"attempt_id"`
	ExpiresAt time.Time `json:"expires_at"`
}

// List uses an encrypted, exact-scope cursor and an immutable keyset. It never
// queries arbitrary text or falls back to another owner/domain/conversation.
func (s *Service) List(ctx context.Context, scope Scope, query Query, cursor string) (Page, error) {
	if !s.ExplainEnabled() {
		return Page{}, ErrDisabled
	}
	if !scope.Valid() {
		return Page{}, ErrNotFound
	}
	if s.repo == nil || s.cipher == nil {
		return Page{}, ErrUnavailable
	}
	if query.Limit == 0 {
		query.Limit = 20
	}
	if query.Limit < 1 || query.Limit > 100 || (query.RootID != "" && !opaqueID(query.RootID)) {
		return Page{}, ErrInvalid
	}
	if cursor != "" {
		if len(cursor) > 4096 {
			return Page{}, ErrInvalid
		}
		data, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil {
			return Page{}, ErrInvalid
		}
		plain, err := s.cipher.Decrypt(string(data))
		if err != nil || len(plain) > 2048 {
			return Page{}, ErrInvalid
		}
		var c cursorEnvelope
		decoder := json.NewDecoder(strings.NewReader(plain))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&c) != nil || c.Version != 1 || c.Scope != scope || c.RootID != query.RootID || !c.ExpiresAt.After(s.now()) || !opaqueID(c.AttemptID) || c.Before.IsZero() || c.After.IsZero() {
			return Page{}, ErrInvalid
		}
		query.Before, query.AfterStartedAt, query.AfterAttemptID = c.Before, c.After, c.AttemptID
	} else {
		if !query.AfterStartedAt.IsZero() || query.AfterAttemptID != "" || !query.Before.IsZero() {
			return Page{}, ErrInvalid
		}
		query.Before = s.now()
	}
	generation, err := s.repo.Epoch(ctx, scope)
	if err != nil || generation != scope.Generation {
		return Page{}, ErrNotFound
	}
	records, err := s.repo.List(ctx, scope, query)
	if err != nil {
		return Page{}, err
	}
	if len(records) > query.Limit {
		return Page{}, ErrUnavailable
	}
	page := Page{Items: make([]Observation, 0, len(records)), Quality: QualityPartial}
	for i := range records {
		record := &records[i]
		item, decodeErr := s.decode(scope, *record)
		if decodeErr != nil {
			return Page{}, decodeErr
		}
		page.Items = append(page.Items, item)
	}
	if len(records) == query.Limit {
		last := records[len(records)-1]
		plain, marshalErr := json.Marshal(cursorEnvelope{Version: 1, Scope: scope, RootID: query.RootID, Before: query.Before, After: last.StartedAt, AttemptID: last.AttemptID, ExpiresAt: s.now().Add(5 * time.Minute)})
		if marshalErr != nil {
			return Page{}, ErrUnavailable
		}
		ciphertext, encryptErr := s.cipher.Encrypt(string(plain))
		if encryptErr != nil {
			return Page{}, ErrUnavailable
		}
		page.NextCursor = base64.RawURLEncoding.EncodeToString([]byte(ciphertext))
	}
	// Recheck after ALL decryptions and cursor preparation, not just before
	// reading rows. The caller still rechecks its channel/API delivery fence.
	generation, err = s.repo.Epoch(ctx, scope)
	if err != nil || generation != scope.Generation {
		return Page{}, ErrNotFound
	}
	return page, nil
}

// Doctor renders available scoped history without model, network or paid probes.
func (s *Service) Doctor(ctx context.Context, scope Scope, locale string) (string, error) {
	if !s.ExplainEnabled() {
		return "", ErrDisabled
	}
	page, err := s.List(ctx, scope, Query{Limit: 5}, "")
	if err != nil {
		if strings.HasPrefix(locale, "ru") {
			return "История диагностики сейчас недоступна. Текущее состояние подключений этой командой не проверялось.", err
		}
		return "Diagnostic history is unavailable. This command did not test the current health of your connections.", err
	}
	if len(page.Items) == 0 {
		if strings.HasPrefix(locale, "ru") {
			return "В этом контексте нет доступных диагностических записей. Это не подтверждает исправность подключений.", nil
		}
		return "There are no available diagnostic records in this context. This does not establish connection health.", nil
	}
	var output strings.Builder
	if strings.HasPrefix(locale, "ru") {
		output.WriteString("Последние доступные операции в текущем контексте:\n")
	} else {
		output.WriteString("Recent available operations in this context:\n")
	}
	for i := range page.Items {
		item := &page.Items[i]
		output.WriteString(RenderObservation(*item, locale))
		output.WriteString("\n")
	}
	if strings.HasPrefix(locale, "ru") {
		output.WriteString("История может быть неполной; новых сетевых или платных проверок не выполнялось.")
	} else {
		output.WriteString("History may be incomplete; no new network or paid checks were performed.")
	}
	return output.String(), nil
}
