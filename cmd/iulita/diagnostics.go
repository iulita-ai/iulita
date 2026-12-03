package main

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnosticruntime"
	"github.com/iulita-ai/iulita/internal/mcpclient"
	"github.com/iulita-ai/iulita/internal/metrics"
	"github.com/iulita-ai/iulita/internal/modelruntime"
	"github.com/iulita-ai/iulita/internal/remoteaccess"
	"github.com/iulita-ai/iulita/internal/skill"
	googleskill "github.com/iulita-ai/iulita/internal/skill/google"
	slackskill "github.com/iulita-ai/iulita/internal/skill/slack"

	"go.uber.org/zap"

	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
)

func bootstrapDiagnostics(ctx context.Context, cfg *config.Config, values *config.Store, store *sqlite.Store, encryptor *config.Encryptor) (*diagnostics.Service, error) {
	for _, entry := range []struct {
		key string
		dst *bool
	}{
		{"diagnostics.observe.enabled", &cfg.Diagnostics.Observe.Enabled},
		{"diagnostics.persist.enabled", &cfg.Diagnostics.Persist.Enabled},
		{"diagnostics.explain.enabled", &cfg.Diagnostics.Explain.Enabled},
		{"diagnostics.active.enabled", &cfg.Diagnostics.Active.Enabled},
		{"diagnostics.recovery.enabled", &cfg.Diagnostics.Recovery.Enabled},
	} {
		if value, ok := values.GetEffective(entry.key); ok {
			parsed, err := strconv.ParseBool(value)
			if err != nil {
				return nil, fmt.Errorf("invalid boolean for %s", entry.key)
			}
			*entry.dst = parsed
		}
	}
	if err := cfg.Diagnostics.Validate(); err != nil {
		return nil, err
	}
	options := diagnostics.DefaultOptions()
	options.Observe, options.Persist, options.Explain = cfg.Diagnostics.Observe.Enabled, cfg.Diagnostics.Persist.Enabled, cfg.Diagnostics.Explain.Enabled
	options.Active, options.Recovery = cfg.Diagnostics.Active.Enabled, cfg.Diagnostics.Recovery.Enabled
	var cipher diagnostics.Cipher
	if encryptor != nil {
		cipher = encryptor
	} // avoid a typed nil cipher interface.
	service, err := diagnostics.NewService(store.DiagnosticRepository(), cipher, options)
	if err != nil {
		return nil, fmt.Errorf("initialize private diagnostics: %w", err)
	}
	service.Start(ctx)
	return service, nil
}

func closeDiagnostics(service *diagnostics.Service, logger *zap.Logger) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if service != nil {
		if err := service.Close(ctx); err != nil {
			logger.Warn("diagnostic journal shutdown incomplete", zap.Error(err))
		}
	}
}

func diagnosticMetrics(cfg *config.Config, service *diagnostics.Service) http.Handler {
	if !cfg.Metrics.Enabled {
		return nil
	}
	return metrics.NewDiagnosticMetrics(service)
}

func bootstrapDiagnosticRuntime(cfg *config.Config, store *sqlite.Store, cipher diagnostics.Cipher, mcp *mcpclient.Service, remote *remoteaccess.Service, models *modelruntime.Manager, google *googleskill.Client, slack *slackskill.Client, registry *skill.Registry, observer *diagnostics.Service) (*diagnosticruntime.Runtime, error) {
	providers := map[string]diagnosticruntime.NativeProvider{}
	providers["tool_binding"] = diagnosticruntime.NativeProvider{Family: diagnostics.FamilyLocal, State: func(ctx context.Context, scope diagnostics.Scope, ref string) (diagnosticruntime.NativeState, error) {
		items := registry.DiagnosticInventoryFor(ctx, scope.OwnerID, "regular")
		for i := range items {
			item := &items[i]
			if item.Tool != ref || !item.Builtin {
				continue
			}
			if item.State == "unknown" {
				return diagnosticruntime.NativeState{}, diagnostics.ErrUnavailable
			}
			return diagnosticruntime.NativeState{BindingRevision: item.Binding + ":" + item.Descriptor.Revision + ":" + item.State, Configured: item.State == "enabled" || item.State == "disabled", Authorized: item.State == "enabled"}, nil
		}
		return diagnosticruntime.NativeState{}, diagnostics.ErrNotFound
	}}
	if google != nil {
		state := func(ctx context.Context, scope diagnostics.Scope, ref string) (diagnosticruntime.NativeState, error) {
			value, err := google.DiagnosticState(ctx, scope.OwnerID, ref)
			return diagnosticruntime.NativeState{BindingRevision: value.BindingRevision, Configured: value.Configured, Authorized: value.Authorized, Healthy: value.Healthy, RefreshPossible: value.RefreshPossible}, err
		}
		providers["google_account"] = diagnosticruntime.NativeProvider{Family: diagnostics.FamilyGoogle, State: state, Refresh: func(ctx context.Context, scope diagnostics.Scope, ref string) error {
			return google.DiagnosticRefresh(ctx, scope.OwnerID, ref)
		}, VerifyRefresh: func(ctx context.Context, scope diagnostics.Scope, ref string) (bool, error) {
			value, err := state(ctx, scope, ref)
			return value.Healthy && value.Authorized, err
		}, MaxRefreshDispatches: 2}
	}
	if slack != nil {
		state := func(ctx context.Context, scope diagnostics.Scope, ref string) (diagnosticruntime.NativeState, error) {
			value, err := slack.DiagnosticState(ctx, scope.OwnerID, ref)
			return diagnosticruntime.NativeState{BindingRevision: value.BindingRevision, Configured: value.Configured, Authorized: value.Authorized, Healthy: value.Healthy, RefreshPossible: value.RefreshPossible}, err
		}
		providers["slack_account"] = diagnosticruntime.NativeProvider{Family: diagnostics.FamilySlack, State: state, Refresh: func(ctx context.Context, scope diagnostics.Scope, ref string) error {
			return slack.DiagnosticRefresh(ctx, scope.OwnerID, ref)
		}, VerifyRefresh: func(ctx context.Context, scope diagnostics.Scope, ref string) (bool, error) {
			value, err := state(ctx, scope, ref)
			return value.Healthy && value.Authorized, err
		}, MaxRefreshDispatches: 2}
	}
	return diagnosticruntime.New(diagnosticruntime.Dependencies{Repository: store.DiagnosticRepository(), Cipher: cipher, MCP: mcp, RemoteAccess: remote, Models: models, Providers: providers, ObserveCheckOutcome: observer.RecordCheckOutcome, AuthorizeScope: func(ctx context.Context, scope diagnostics.Scope) error {
		user, err := store.GetUser(ctx, scope.OwnerID)
		if err != nil || user == nil || user.Disabled || user.MustChangePass {
			return diagnostics.ErrNotFound
		}
		epoch, err := store.DiagnosticRepository().Epoch(ctx, scope)
		if err != nil || epoch != scope.Generation {
			return diagnostics.ErrNotFound
		}
		return nil
	}}, diagnosticruntime.Options{Active: cfg.Diagnostics.Active.Enabled, Recovery: cfg.Diagnostics.Recovery.Enabled})
}
