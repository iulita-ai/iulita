package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/uptrace/bun"

	"github.com/iulita-ai/iulita/internal/profile"
	"github.com/iulita-ai/iulita/internal/security"
)

var profileSchema = []string{
	`CREATE TABLE IF NOT EXISTS profile_only_replies (
		message_id INTEGER PRIMARY KEY REFERENCES chat_messages(id) ON DELETE CASCADE)`,
	`CREATE TRIGGER IF NOT EXISTS remove_profile_only_reply AFTER DELETE ON chat_messages BEGIN
		DELETE FROM profile_only_replies WHERE message_id=old.id;
		END`,
	`CREATE TABLE IF NOT EXISTS profile_scopes (
		owner_id TEXT NOT NULL, kind TEXT NOT NULL, chat TEXT NOT NULL, generation INTEGER NOT NULL,
		instance TEXT NOT NULL, actor TEXT NOT NULL, enabled INTEGER NOT NULL, from_ms INTEGER NOT NULL,
		PRIMARY KEY(owner_id,kind,chat,generation),
		FOREIGN KEY(owner_id) REFERENCES users(id) ON DELETE CASCADE)`,
	`CREATE TABLE IF NOT EXISTS profile_inputs (
		owner_id TEXT NOT NULL, kind TEXT NOT NULL, chat TEXT NOT NULL, generation INTEGER NOT NULL,
		message_id TEXT NOT NULL, sequence INTEGER NOT NULL, at_ms INTEGER NOT NULL, source_digest TEXT NOT NULL,
		key TEXT NOT NULL, entry_kind TEXT NOT NULL, value TEXT NOT NULL, identity_digest TEXT NOT NULL,
		PRIMARY KEY(owner_id,kind,chat,generation,message_id),
		FOREIGN KEY(owner_id,kind,chat,generation) REFERENCES profile_scopes(owner_id,kind,chat,generation) ON DELETE CASCADE)`,
	`CREATE INDEX IF NOT EXISTS profile_inputs_owner_key ON profile_inputs(owner_id,key,at_ms DESC)`,
	`CREATE TABLE IF NOT EXISTS profile_decisions (
		owner_id TEXT NOT NULL, key TEXT NOT NULL, action TEXT NOT NULL, value TEXT NOT NULL,
		basis TEXT NOT NULL, at_ms INTEGER NOT NULL, PRIMARY KEY(owner_id,key),
		FOREIGN KEY(owner_id) REFERENCES users(id) ON DELETE CASCADE)`,
	`CREATE TABLE IF NOT EXISTS profile_backfill (
		owner_id TEXT NOT NULL, kind TEXT NOT NULL, chat TEXT NOT NULL, generation INTEGER NOT NULL,
		after_seq INTEGER NOT NULL DEFAULT 0, touched_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY(owner_id,kind,chat,generation),
		FOREIGN KEY(owner_id,kind,chat,generation) REFERENCES profile_scopes(owner_id,kind,chat,generation) ON DELETE CASCADE)`,
	`CREATE TABLE IF NOT EXISTS profile_legacy_sources (
		message_id INTEGER PRIMARY KEY, owner_id TEXT NOT NULL, chat TEXT NOT NULL, kind TEXT NOT NULL,
		actor TEXT NOT NULL, instance TEXT NOT NULL, source_digest TEXT NOT NULL, at_ms INTEGER NOT NULL,
		FOREIGN KEY(message_id) REFERENCES chat_messages(id) ON DELETE CASCADE)`,
	`CREATE INDEX IF NOT EXISTS profile_legacy_by_chat ON profile_legacy_sources(owner_id,kind,chat,message_id)`,
	`CREATE TRIGGER IF NOT EXISTS remove_legacy_profile_source AFTER DELETE ON chat_messages BEGIN
		DELETE FROM profile_legacy_sources WHERE message_id=old.id;
		DELETE FROM profile_inputs WHERE owner_id=old.user_id AND kind IN ('telegram','web') AND chat=old.chat_id AND generation=0 AND message_id=CAST(old.id AS TEXT);
		END`,
}

type profileRef struct {
	profile.Source
	Digest, Key, EntryKind, Value, Identity string
}

type profileDecision struct {
	Action, Value, Basis string
	At                   time.Time
}

type profileView struct {
	entry    profile.Entry
	evidence []profile.Evidence
	basis    string
}

// SetProfileScope updates the consent range for a single owned conversation.
func (s *Store) SetProfileScope(ctx context.Context, scope profile.Scope, enabled bool, from time.Time) error {
	if scope.Owner == "" || scope.Chat == "" || (scope.Kind != "telegram" && scope.Kind != "web" && scope.Kind != "workspace" && scope.Kind != "mobile") {
		return profile.ErrInvalid
	}
	if allowed, err := s.CanUsePersonalMemory(ctx, scope.Owner); err != nil || !allowed {
		return profile.ErrUnavailable
	}
	if scope.Generation == 0 && !s.validLegacyProfileScope(ctx, scope) {
		return profile.ErrUnavailable
	}
	return s.runWriteTransaction(ctx, func(ctx context.Context, tx bun.IDB) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO profile_scopes(owner_id,kind,chat,generation,instance,actor,enabled,from_ms)
			VALUES (?,?,?,?,?,?,?,?)
			ON CONFLICT(owner_id,kind,chat,generation) DO UPDATE SET enabled=excluded.enabled,from_ms=excluded.from_ms
			WHERE instance=excluded.instance AND actor=excluded.actor`,
			scope.Owner, scope.Kind, scope.Chat, scope.Generation, scope.Instance, scope.Actor, enabled, from.UnixMilli()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM profile_backfill WHERE owner_id=? AND kind=? AND chat=? AND generation=?`, scope.Owner, scope.Kind, scope.Chat, scope.Generation); err != nil {
			return err
		}
		if !enabled {
			_, err := tx.ExecContext(ctx, `DELETE FROM profile_inputs WHERE owner_id=? AND kind=? AND chat=? AND generation=?`, scope.Owner, scope.Kind, scope.Chat, scope.Generation)
			return err
		}
		if scope.Generation != 0 || from.Before(time.Now().Add(-time.Hour)) {
			_, err := tx.ExecContext(ctx, `INSERT INTO profile_backfill(owner_id,kind,chat,generation) VALUES(?,?,?,?)`, scope.Owner, scope.Kind, scope.Chat, scope.Generation)
			return err
		}
		return nil
	})
}

func (s *Store) validLegacyProfileScope(ctx context.Context, scope profile.Scope) bool {
	switch scope.Kind {
	case "web":
		return scope.Actor == scope.Owner && scope.Chat == "web:"+scope.Owner
	case "telegram":
		actor, err := strconv.ParseInt(scope.Actor, 10, 64)
		if err != nil || actor <= 0 {
			return false
		}
		user, err := s.GetUserByChannel(ctx, "telegram", scope.Actor)
		if err != nil || user == nil || user.Disabled || user.ID != scope.Owner {
			return false
		}
		route, err := s.GetTelegramRoute(ctx, scope.Chat)
		if err != nil {
			return false
		}
		if route == nil {
			return scope.Chat == scope.Actor
		}
		return route.OwnerID == scope.Owner && route.ChatID == actor && route.InstanceID == scope.Instance && route.Private && route.BotID > 0
	default:
		return false
	}
}

// RecordProfileInput accepts one native user message. Durable references only
// retain a typed value and digests. Source text stays in the source transcript.
func (s *Store) RecordProfileInput(ctx context.Context, ref profile.Source, text string) error {
	if ref.Owner == "" || ref.ID == "" || ref.Sequence == 0 || ref.At.IsZero() {
		return profile.ErrInvalid
	}
	if allowed, err := s.CanUsePersonalMemory(ctx, ref.Owner); err != nil || !allowed {
		return profile.ErrUnavailable
	}
	if ref.Generation == 0 {
		if !s.validLegacyProfileScope(ctx, profile.Scope{Owner: ref.Owner, Kind: ref.Kind, Chat: ref.Chat, Instance: ref.Instance, Actor: ref.Actor}) {
			return profile.ErrUnavailable
		}
	}
	return s.runWriteTransaction(ctx, func(ctx context.Context, tx bun.IDB) error {
		return recordProfileInput(ctx, tx, ref, text)
	})
}

func recordProfileInput(ctx context.Context, tx bun.IDB, ref profile.Source, text string) error {
	candidate := profile.Extract(text)
	if ref.Generation == 0 {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO profile_legacy_sources(message_id,owner_id,chat,kind,actor,instance,source_digest,at_ms)
			SELECT id,user_id,chat_id,?,?,?,?,? FROM chat_messages WHERE id=? AND user_id=? AND chat_id=? AND role='user' AND content=?`,
			ref.Kind, ref.Actor, ref.Instance, profile.Digest(text), ref.At.UnixMilli(), ref.ID, ref.Owner, ref.Chat, text); err != nil {
			return err
		}
	}
	if ref.Kind == "telegram" && ref.Generation == 0 {
		// A proven private Telegram source participates by default. An
		// explicit off decision always takes precedence.
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO profile_scopes(owner_id,kind,chat,generation,instance,actor,enabled,from_ms)
			VALUES(?,?,?,0,?,?,1,0)`, ref.Owner, ref.Kind, ref.Chat, ref.Instance, ref.Actor); err != nil {
			return err
		}
	}
	if candidate.ID == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO profile_inputs(owner_id,kind,chat,generation,message_id,sequence,at_ms,source_digest,key,entry_kind,value,identity_digest)
		SELECT owner_id,kind,chat,generation,?,?,?,?,?,?,?,? FROM profile_scopes
		WHERE owner_id=? AND kind=? AND chat=? AND generation=? AND instance=? AND actor=? AND enabled=1 AND from_ms<=?`,
		ref.ID, ref.Sequence, ref.At.UnixMilli(), profile.Digest(text), candidate.ID, candidate.Kind, candidate.Value, profile.QuestionIdentity(text),
		ref.Owner, ref.Kind, ref.Chat, ref.Generation, ref.Instance, ref.Actor, ref.At.UnixMilli())
	return err
}

// RegisterProfileReader attaches a native workspace or mobile store before serving turns.
func (s *Store) RegisterProfileReader(kind string, reader profile.Reader, history profile.BatchReader) {
	if kind != "mobile" && kind != "workspace" {
		return
	}
	if reader != nil {
		s.profileReaders.Store(kind, reader)
	}
	if history != nil {
		s.profileBatches.Store(kind, history)
	}
}

func (s *Store) readProfileRef(ctx context.Context, ref profile.Source) (string, error) {
	if ref.Generation != 0 {
		registered, _ := s.profileReaders.Load(ref.Kind)
		reader, ok := registered.(profile.Reader)
		if !ok {
			return "", nil
		}
		return reader(ctx, ref)
	}
	var text, stamp string
	err := s.db.QueryRowContext(ctx, `SELECT m.content,p.source_digest FROM chat_messages m JOIN profile_legacy_sources p ON p.message_id=m.id
		WHERE m.id=? AND m.user_id=? AND m.chat_id=? AND m.role='user' AND p.owner_id=m.user_id AND p.chat=m.chat_id
		AND p.kind=? AND p.actor=? AND p.instance=?
		AND NOT EXISTS(SELECT 1 FROM telegram_topic_deletions d WHERE d.conversation_id=m.chat_id AND d.status IN ('deleting','deleted'))
		AND NOT EXISTS(SELECT 1 FROM telegram_topic_states t WHERE t.conversation_id=m.chat_id AND t.status IN ('deleting','deleted'))
		AND ((p.kind='web' AND p.actor=m.user_id AND m.chat_id='web:'||m.user_id) OR
			(p.kind='telegram' AND EXISTS(SELECT 1 FROM user_channels u WHERE u.user_id=m.user_id AND u.channel_type='telegram'
				AND u.channel_user_id=p.actor AND u.enabled=1)
			  AND (EXISTS(SELECT 1 FROM telegram_conversation_routes r WHERE r.conversation_id=m.chat_id AND r.owner_id=m.user_id
				AND r.instance_id=p.instance AND CAST(r.chat_id AS TEXT)=p.actor AND r.private=1 AND r.bot_id>0)
			  OR (p.actor=m.chat_id AND NOT EXISTS(SELECT 1 FROM telegram_conversation_routes r WHERE r.conversation_id=m.chat_id)))))`,
		ref.ID, ref.Owner, ref.Chat, ref.Kind, ref.Actor, ref.Instance).Scan(&text, &stamp)
	if err == nil && profile.Digest(text) != stamp {
		return "", nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return text, err
}

func (s *Store) profileView(ctx context.Context, owner string) ([]profileView, error) {
	allowed, err := s.CanUsePersonalMemory(ctx, owner)
	if err != nil || !allowed {
		return nil, profile.ErrUnavailable
	}
	rows, err := s.db.QueryContext(ctx, `SELECT i.kind,i.chat,i.generation,sc.instance,sc.actor,i.message_id,i.sequence,i.at_ms,i.source_digest,i.key,i.entry_kind,i.value,i.identity_digest
		FROM profile_inputs i JOIN profile_scopes sc USING(owner_id,kind,chat,generation)
		WHERE i.owner_id=? AND sc.enabled=1 AND i.at_ms>=sc.from_ms AND i.at_ms>=?
		ORDER BY i.at_ms DESC,i.sequence DESC,i.kind,i.message_id DESC LIMIT 120`, owner, time.Now().AddDate(-1, 0, 0).UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // Explicit close below reports read failures.
	var refs []profileRef
	for rows.Next() {
		var ref profileRef
		var at int64
		if err = rows.Scan(&ref.Kind, &ref.Chat, &ref.Generation, &ref.Instance, &ref.Actor, &ref.ID, &ref.Sequence, &at, &ref.Digest, &ref.Key, &ref.EntryKind, &ref.Value, &ref.Identity); err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		ref.Owner, ref.At = owner, time.UnixMilli(at)
		refs = append(refs, ref)
	}
	if readErr := errors.Join(rows.Err(), rows.Close()); readErr != nil {
		return nil, readErr
	}
	decisions, err := s.profileDecisions(ctx, owner)
	if err != nil {
		return nil, err
	}
	byKey := make(map[string]*profileView)
	seen := make(map[string]bool)
	for i := range refs {
		ref := &refs[i]
		if decision, exists := decisions[ref.Key]; exists && !ref.At.After(decision.At) {
			continue
		}
		if (byKey[ref.Key] != nil && byKey[ref.Key].entry.Count >= 12) || seen[ref.Key+"|"+ref.Identity] {
			continue
		}
		if ref.Key == "home_city" && byKey[ref.Key] != nil {
			continue
		}
		text, err := s.readProfileRef(ctx, ref.Source)
		if err != nil {
			return nil, err
		}
		if text == "" || profile.Digest(text) != ref.Digest {
			continue
		}
		checked := profile.Extract(text)
		if checked.ID != ref.Key || checked.Kind != ref.EntryKind || checked.Value != ref.Value {
			continue
		}
		seen[ref.Key+"|"+ref.Identity] = true
		v := byKey[ref.Key]
		if v == nil {
			v = &profileView{entry: profile.Entry{ID: ref.Key, Kind: ref.EntryKind, Value: ref.Value, At: ref.At.UTC()}}
			byKey[ref.Key] = v
		}
		v.entry.Count++
		v.basis += fmt.Sprintf("%s/%s/%d/%s/%s|", ref.Kind, ref.Chat, ref.Generation, ref.ID, ref.Digest)
		if len(v.evidence) < 4 {
			v.evidence = append(v.evidence, profile.Evidence{Source: ref.Source, Text: security.RedactSensitiveText(text)})
		}
	}
	for key, decision := range decisions {
		if decision.Action == "forget" || (byKey[key] != nil && byKey[key].entry.At.After(decision.At)) {
			continue
		}
		if decision.Action != "correct" && decision.Action != "confirm" {
			continue
		}
		byKey[key] = &profileView{
			entry:    profile.Entry{ID: key, Kind: "fact", Value: decision.Value, At: decision.At, Count: 1, Manual: true},
			basis:    decision.Basis + decision.At.Format(time.RFC3339Nano) + decision.Value,
			evidence: []profile.Evidence{{Source: profile.Source{Kind: "confirmation", At: decision.At}, Text: decision.Value}},
		}
	}
	result := make([]profileView, 0, len(byKey))
	for _, v := range byKey {
		if v.entry.Kind == "retraction" || (v.entry.Kind == "observation" && v.entry.Count < 2) {
			continue
		}
		v.entry.Revision = profile.Digest(owner + "|" + v.entry.ID + "|" + v.basis)[:16]
		result = append(result, *v)
	}
	slices.SortFunc(result, func(a, b profileView) int {
		if c := b.entry.At.Compare(a.entry.At); c != 0 {
			return c
		}
		if a.entry.ID < b.entry.ID {
			return -1
		}
		if a.entry.ID > b.entry.ID {
			return 1
		}
		return 0
	})
	return result, nil
}

func (s *Store) profileDecisions(ctx context.Context, owner string) (map[string]profileDecision, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key,action,value,basis,at_ms FROM profile_decisions WHERE owner_id=?`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // rows.Err reports scan failures.
	result := make(map[string]profileDecision)
	for rows.Next() {
		var key string
		var d profileDecision
		var at int64
		if err := rows.Scan(&key, &d.Action, &d.Value, &d.Basis, &at); err != nil {
			return nil, err
		}
		d.At = time.UnixMilli(at).UTC()
		result[key] = d
	}
	return result, rows.Err()
}

// ProfileEntries returns claims backed by live evidence or an explicit owner decision.
func (s *Store) ProfileEntries(ctx context.Context, owner string) ([]profile.Entry, error) {
	view, err := s.profileView(ctx, owner)
	entries := make([]profile.Entry, 0, len(view))
	for i := range view {
		entries = append(entries, view[i].entry)
	}
	return entries, err
}

// ProfileEvidence resolves a specific current revision for its owner.
func (s *Store) ProfileEvidence(ctx context.Context, owner, id, revision string) ([]profile.Evidence, error) {
	item, err := s.findProfileEntry(ctx, owner, id, revision)
	if err != nil {
		return nil, err
	}
	return item.evidence, nil
}

func (s *Store) findProfileEntry(ctx context.Context, owner, id, revision string) (profileView, error) {
	view, err := s.profileView(ctx, owner)
	if err != nil {
		return profileView{}, err
	}
	for i := range view {
		v := &view[i]
		if v.entry.ID == id {
			if v.entry.Revision != revision {
				return profileView{}, profile.ErrConflict
			}
			return *v, nil
		}
	}
	return profileView{}, profile.ErrNotFound
}

// ProfileDecision applies an owner decision against the revision they saw.
func (s *Store) ProfileDecision(ctx context.Context, owner, id, revision, action, replacement string) error {
	if action != "correct" && action != "confirm" && action != "forget" {
		return profile.ErrInvalid
	}
	decisionMutex := &s.profileDecisionMu
	decisionMutex.Lock()
	defer decisionMutex.Unlock()
	item, err := s.findProfileEntry(ctx, owner, id, revision)
	if err != nil {
		return err
	}
	value := ""
	if action != "forget" {
		if item.entry.Kind != "fact" {
			return profile.ErrInvalid
		}
		value = item.entry.Value
		if action == "correct" {
			if !profile.ValidCity(replacement) {
				return profile.ErrInvalid
			}
			value = replacement
		}
	}
	at := max(time.Now().UnixMilli(), item.entry.At.UnixMilli())
	_, err = s.db.ExecContext(ctx, `INSERT INTO profile_decisions(owner_id,key,action,value,basis,at_ms)
		VALUES(?,?,?,?,?,?) ON CONFLICT(owner_id,key) DO UPDATE SET action=excluded.action,value=excluded.value,basis=excluded.basis,at_ms=excluded.at_ms`,
		owner, id, action, value, revision, at)
	return err
}
