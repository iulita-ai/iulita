package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
	"go.uber.org/zap"
)

func TestBootstrapDiagnosticsAutomaticDefaultsAndExplicitSourceOverrides(t *testing.T) {
	for _, mode := range []string{"no_vault", "vault", "toml_active_off", "env_observe_off", "db_recovery_off", "explicit_durable_without_vault", "db_invalid_boolean", "db_fixes_toml_dependency"} {
		t.Run(mode, func(t *testing.T) {
			directory := t.TempDir()
			paths := &config.Paths{ConfigDir: directory, DataDir: directory}
			text := ""
			switch mode {
			case "toml_active_off":
				text = "[diagnostics.active]\nenabled=false\n"
			case "env_observe_off":
				t.Setenv("IULITA_DIAGNOSTICS_OBSERVE_ENABLED", "false")
			case "explicit_durable_without_vault":
				text = "[diagnostics.persist]\nenabled=true\n"
			case "db_fixes_toml_dependency":
				text = "[diagnostics.observe]\nenabled=false\n[diagnostics.persist]\nenabled=true\n"
			}
			path := filepath.Join(directory, "config.toml")
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, base, _, err := config.Load(path, paths)
			if err != nil {
				t.Fatal(err)
			}
			store, err := sqlite.New(cfg.Storage.Path)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			if err = store.RunMigrations(context.Background()); err != nil {
				t.Fatal(err)
			}
			var cipher *config.Encryptor
			if mode != "no_vault" && mode != "explicit_durable_without_vault" {
				cipher, err = config.NewEncryptor(make([]byte, 32))
				if err != nil {
					t.Fatal(err)
				}
			}
			if mode == "db_recovery_off" {
				if err = store.SaveConfigOverride(context.Background(), &domain.ConfigOverride{Key: "diagnostics.recovery.enabled", Value: "false"}); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "db_invalid_boolean" {
				if err = store.SaveConfigOverride(context.Background(), &domain.ConfigOverride{Key: "diagnostics.active.enabled", Value: "not-a-bool"}); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "db_fixes_toml_dependency" {
				if err = store.SaveConfigOverride(context.Background(), &domain.ConfigOverride{Key: "diagnostics.observe.enabled", Value: "true"}); err != nil {
					t.Fatal(err)
				}
			}
			values := config.NewStore(cfg, base, store, cipher, zap.NewNop())
			if err = values.LoadOverrides(context.Background()); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			service, err := bootstrapDiagnostics(ctx, cfg, values, store, cipher)
			if mode == "explicit_durable_without_vault" || mode == "db_invalid_boolean" {
				if err == nil || service != nil {
					t.Fatal("unsafe explicit configuration accepted", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer closeDiagnostics(service, zap.NewNop())
			if err = cfg.Validate(config.ValidateSetup); err != nil {
				t.Fatal("final source precedence did not validate", err)
			}
			if mode == "no_vault" {
				if !service.ObserveEnabled() || !service.ExplainEnabled() || service.PersistEnabled() || cfg.Diagnostics.Active.Enabled || cfg.Diagnostics.Recovery.Enabled || cfg.Diagnostics.UnavailableReason != "encryption_unavailable" {
					t.Fatal("no-vault defaults unsafe", cfg.Diagnostics)
				}
				owner := uuid.NewString()
				if err = store.CreateUser(ctx, &domain.User{ID: owner, Username: owner, PasswordHash: "synthetic"}); err != nil {
					t.Fatal(err)
				}
				scope := diagnostics.Scope{OwnerID: owner, CallerID: owner, ConversationID: "web:" + owner, Domain: diagnostics.DomainPersonal, Generation: 1, Private: true}
				bound, bindErr := service.BindScope(ctx, scope)
				if bindErr != nil {
					t.Fatal(bindErr)
				}
				captured, ok := diagnostics.ScopeFrom(bound)
				if !ok || captured.Generation == 0 || service.CheckScope(bound, captured) != nil {
					t.Fatal("transient scope lacks canonical lifecycle authority")
				}
				child, observation := diagnostics.Begin(bound, diagnostics.FamilyLocal, "list")
				diagnostics.End(child, observation, diagnostics.Success(diagnostics.VerifyResourceReadback, "local-v1", time.Now()))
				if service.Stats().Persisted != 0 || service.Stats().QueueBytes != 0 {
					t.Fatal("transient diagnosis enqueued private history")
				}
				records, listErr := store.DiagnosticRepository().List(ctx, scope, diagnostics.Query{Limit: 10, Before: time.Now()})
				if listErr != nil || len(records) != 0 {
					t.Fatal("no-vault observation persisted", listErr)
				}
				if _, readErr := service.Read(bound, captured, uuid.NewString()); !errors.Is(readErr, diagnostics.ErrUnavailable) {
					t.Fatal("no-vault history read became available", readErr)
				}
				if _, readErr := service.List(bound, captured, diagnostics.Query{Limit: 10}, ""); !errors.Is(readErr, diagnostics.ErrUnavailable) {
					t.Fatal("no-vault history list became available", readErr)
				}
				return
			}
			if mode == "env_observe_off" {
				if service.ObserveEnabled() || service.PersistEnabled() || cfg.Diagnostics.Active.Enabled || cfg.Diagnostics.Recovery.Enabled || !service.ExplainEnabled() {
					t.Fatal("env opt-out ignored", cfg.Diagnostics)
				}
				return
			}
			if !service.ObserveEnabled() || !service.ExplainEnabled() || !service.PersistEnabled() {
				t.Fatal("passive encrypted defaults not enabled", cfg.Diagnostics)
			}
			if mode == "toml_active_off" {
				if cfg.Diagnostics.Active.Enabled || cfg.Diagnostics.Recovery.Enabled {
					t.Fatal("TOML opt-out ignored")
				}
			} else if !cfg.Diagnostics.Active.Enabled {
				t.Fatal("automatic action availability missing")
			}
			if mode == "db_recovery_off" && cfg.Diagnostics.Recovery.Enabled {
				t.Fatal("DB opt-out ignored")
			}
			status := store.DiagnosticHeadroomStatus()
			if !status.Configured || status.MinimumBytes != sqlite.DefaultDiagnosticMinFreeBytes {
				t.Fatal("always-on durable storage lacks admission guard", status)
			}
			if service.Stats().Queued != 0 || service.Stats().Persisted != 0 || len(service.Stats().CheckOutcomes) != 0 {
				t.Fatal("bootstrap started diagnostic checks")
			}
		})
	}
}
