package sqlite

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
)

// BenchmarkDiagnosticShadow compares the same SQLite message/read workload on
// independent disk fixtures. It reports observed latency, allocations and loss;
// it does not claim to represent a production request rate or provider invoice.
func BenchmarkDiagnosticShadow(b *testing.B) {
	for _, enabled := range []bool{false, true} {
		name := "baseline"
		if enabled {
			name = "observe_persist"
		}
		b.Run(name, func(b *testing.B) {
			ctx := context.Background()
			store, err := New(filepath.Join(b.TempDir(), "load.db"))
			if err != nil {
				b.Fatal(err)
			}
			defer store.Close()
			if err = store.RunMigrations(ctx); err != nil {
				b.Fatal(err)
			}
			owner := uuid.NewString()
			if err = store.CreateUser(ctx, &domain.User{ID: owner, Username: owner}); err != nil {
				b.Fatal(err)
			}
			chat := "web:" + owner
			var service *diagnostics.Service
			if enabled {
				cipher, cipherErr := config.NewEncryptor(make([]byte, 32))
				if cipherErr != nil {
					b.Fatal(cipherErr)
				}
				options := diagnostics.DefaultOptions()
				options.Observe = true
				options.Persist = true
				options.Explain = true
				service, err = diagnostics.NewService(store.DiagnosticRepository(), cipher, options)
				if err != nil {
					b.Fatal(err)
				}
				service.Start(ctx)
				defer service.Close(ctx)
				ctx, err = service.BindScope(ctx, diagnostics.Scope{OwnerID: owner, CallerID: owner, ConversationID: chat, Domain: diagnostics.DomainPersonal, Private: true})
				if err != nil {
					b.Fatal(err)
				}
			}
			samples := make([]int64, 0, min(b.N, 100000))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if os.Getenv("IULITA_DIAGNOSTIC_BENCH_STEADY") == "1" {
					time.Sleep(50 * time.Millisecond)
				}
				start := time.Now()
				call := ctx
				var observation diagnostics.Observation
				if enabled {
					call, observation = diagnostics.Begin(ctx, diagnostics.FamilyStorage, "invoke")
				}
				writeErr := store.SaveMessage(call, &domain.ChatMessage{ChatID: chat, UserID: owner, Role: domain.RoleUser, Content: "synthetic-load"})
				if writeErr != nil {
					b.Fatal(writeErr)
				}
				if _, err = store.GetHistory(call, chat, 8); err != nil {
					b.Fatal(err)
				}
				if enabled {
					diagnostics.End(call, observation, diagnostics.Success(diagnostics.VerifyResourceReadback, "load-fixture-v1", time.Now().UTC()))
				}
				if len(samples) < cap(samples) {
					samples = append(samples, time.Since(start).Nanoseconds())
				}
			}
			b.StopTimer()
			sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
			if len(samples) > 0 {
				for _, percentile := range []int{50, 95, 99} {
					index := (len(samples) - 1) * percentile / 100
					b.ReportMetric(float64(samples[index])/1e6, "p"+map[int]string{50: "50", 95: "95", 99: "99"}[percentile]+"-ms")
				}
			}
			b.ReportMetric(float64(runtime.NumGoroutine()), "goroutines")
			if service != nil {
				stats := service.Stats()
				b.ReportMetric(float64(stats.Dropped), "dropped")
				b.ReportMetric(float64(stats.QueueBytes), "queue-bytes")
			}
		})
	}
}
