package diagnose

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"
)

const (
	recentPageSize     = 100
	recentMaxPages     = 3
	defaultRecentLimit = 5
)

type recentRoot struct {
	id            string
	hasTool       bool
	hasDiagnostic bool
	hasProblem    bool
}

func recentTool(item *diagnostics.Observation) bool {
	name, _, _ := strings.Cut(item.Action, ".")
	if name == "diagnose" {
		return false
	}
	if name == "diagnostic_plan" {
		return item.Action == "diagnostic_plan.execute" || item.Action == "diagnostic_plan.cancel"
	}
	if _, reviewed := skill.ReviewedDiagnosticDescriptor(name); reviewed {
		return true
	}
	switch item.Family {
	case diagnostics.FamilyRequest, diagnostics.FamilyQueue, diagnostics.FamilyLLM, diagnostics.FamilyStorage, diagnostics.FamilyDelivery, diagnostics.FamilyDiagnostic:
		return false
	default:
		return item.Result.NativeRef != nil
	}
}

func recentProblem(item *diagnostics.Observation) bool {
	if item.FinishedAt.IsZero() {
		return false
	}
	switch item.Result.Outcome {
	case diagnostics.OutcomeFailed, diagnostics.OutcomeBlocked, diagnostics.OutcomeUnknown, diagnostics.OutcomePartial, diagnostics.OutcomeCancelled:
		return true
	default:
		return false
	}
}

// chooseRecentRoot preserves request order before prioritizing evidence within
// one request. A newer verified tool result must not inherit an older error.
func chooseRecentRoot(items []diagnostics.Observation, current string) string {
	byID := make(map[string]*recentRoot)
	var roots []*recentRoot
	for i := range items {
		item := &items[i]
		if item.RootID == current || item.RootID == "" {
			continue
		}
		root := byID[item.RootID]
		if root == nil {
			root = &recentRoot{id: item.RootID}
			byID[item.RootID] = root
			roots = append(roots, root)
		}
		root.hasTool = root.hasTool || recentTool(item)
		root.hasDiagnostic = root.hasDiagnostic || item.Family == diagnostics.FamilyDiagnostic
		root.hasProblem = root.hasProblem || recentProblem(item)
	}
	for _, root := range roots {
		if root.hasTool || root.hasProblem && !root.hasDiagnostic {
			return root.id
		}
	}
	// Unverified provider/storage bookkeeping is not a connection failure.
	// It may still be the only available evidence; render that uncertainty.
	for _, root := range roots {
		if !root.hasDiagnostic {
			return root.id
		}
	}
	return ""
}

func recentEvidence(items []diagnostics.Observation) []diagnostics.Observation {
	var result []diagnostics.Observation
	for i := range items {
		item := &items[i]
		if recentTool(item) || recentProblem(item) && item.Family != diagnostics.FamilyDiagnostic {
			result = append(result, *item)
		}
	}
	if len(result) == 0 {
		for i := range items {
			item := &items[i]
			if !item.FinishedAt.IsZero() && item.Family != diagnostics.FamilyDiagnostic {
				result = append(result, *item)
			}
		}
	}
	if len(result) == 0 && len(items) > 0 {
		result = append(result, items[0])
	}
	sort.SliceStable(result, func(i, j int) bool {
		return recentProblem(&result[i]) && !recentProblem(&result[j])
	})
	return result
}

func (s *Skill) recent(ctx context.Context, scope diagnostics.Scope, in input, locale string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	current := diagnostics.TraceFrom(ctx).RootID
	cursor := in.Cursor
	var scanned []diagnostics.Observation
	for pageIndex := 0; pageIndex < recentMaxPages; pageIndex++ {
		page, err := s.service.List(ctx, scope, diagnostics.Query{Limit: recentPageSize}, cursor)
		if err != nil {
			return "", err
		}
		scanned = append(scanned, page.Items...)
		cursor = page.NextCursor
		if cursor == "" {
			break
		}
	}
	root := chooseRecentRoot(scanned, current)
	var items []diagnostics.Observation
	if root != "" {
		// Query that exact scoped root again, because interleaved requests and
		// current-turn frames may have hidden its earlier successful steps.
		page, err := s.service.List(ctx, scope, diagnostics.Query{RootID: root, Limit: recentPageSize}, "")
		if err != nil {
			return "", err
		}
		items = recentEvidence(page.Items)
	}
	limit := in.Limit
	if limit == 0 {
		limit = defaultRecentLimit
	}
	truncated := len(items) > limit
	if truncated {
		items = items[:limit]
	}
	ru := strings.HasPrefix(locale, "ru")
	var out strings.Builder
	if len(items) == 0 {
		if ru {
			out.WriteString("В просмотренной части истории нет доступной предыдущей операции с установленным результатом. Записи текущего диагностического запроса исключены.")
		} else {
			out.WriteString("No previous operation with an established result is available in the inspected history. This diagnostic request's own records were excluded.")
		}
	} else {
		if ru {
			out.WriteString("Доступные сведения о предыдущей операции:\n")
		} else {
			out.WriteString("Available evidence about a previous operation:\n")
		}
		for i := range items {
			item := &items[i]
			out.WriteString(diagnostics.RenderObservation(*item, locale))
			if item.Action == "diagnostic_plan.execute" || item.Action == "diagnostic_plan.cancel" {
				if ru {
					out.WriteString(" Это состояние диагностического плана; оно не доказывает результат исходной задачи или остановку удалённого процесса.")
				} else {
					out.WriteString(" This is diagnostic plan state; it does not prove the original task's result or that a remote process stopped.")
				}
			}
			out.WriteByte('\n')
		}
	}
	if ru {
		out.WriteString("\nИстория может быть неполной. Неподтверждённый результат сам по себе не означает сбой подключения или LLM. Новых сетевых проверок или исправлений не выполнялось.")
		if truncated {
			out.WriteString(" Показана только часть операций этого запроса.")
		}
	} else {
		out.WriteString("\nHistory may be incomplete. An unverified result alone does not establish a connection or LLM failure. No new network checks or repairs were performed.")
		if truncated {
			out.WriteString(" Only part of this request's operations is shown.")
		}
	}
	if err := s.service.CheckScope(ctx, scope); err != nil {
		return "", err
	}
	return out.String(), nil
}
