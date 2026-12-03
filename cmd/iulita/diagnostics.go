package main

import (
	"context"
	"fmt"
	"strconv"
	"time"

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
	if cfg.Diagnostics.Active.Enabled || cfg.Diagnostics.Recovery.Enabled {
		return nil, fmt.Errorf("active diagnostics and recovery require reviewed native check adapters; this release provides passive diagnosis")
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
