package skill_test

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/askuser"
	"github.com/iulita-ai/iulita/internal/skill/craft"
	"github.com/iulita-ai/iulita/internal/skill/datetime"
	"github.com/iulita-ai/iulita/internal/skill/delegate"
	"github.com/iulita-ai/iulita/internal/skill/diagnose"
	"github.com/iulita-ai/iulita/internal/skill/diagnosticplan"
	"github.com/iulita-ai/iulita/internal/skill/directives"
	"github.com/iulita-ai/iulita/internal/skill/exchange"
	"github.com/iulita-ai/iulita/internal/skill/filesummary"
	"github.com/iulita-ai/iulita/internal/skill/geolocation"
	"github.com/iulita-ai/iulita/internal/skill/google"
	"github.com/iulita-ai/iulita/internal/skill/httpfetch"
	"github.com/iulita-ai/iulita/internal/skill/insights"
	"github.com/iulita-ai/iulita/internal/skill/locale"
	"github.com/iulita-ai/iulita/internal/skill/mcp"
	"github.com/iulita-ai/iulita/internal/skill/memory"
	"github.com/iulita-ai/iulita/internal/skill/orchestrate"
	"github.com/iulita-ai/iulita/internal/skill/pdfreader"
	"github.com/iulita-ai/iulita/internal/skill/reminders"
	"github.com/iulita-ai/iulita/internal/skill/remoteaccess"
	"github.com/iulita-ai/iulita/internal/skill/schedule"
	"github.com/iulita-ai/iulita/internal/skill/sessionsearch"
	"github.com/iulita-ai/iulita/internal/skill/sharelocation"
	"github.com/iulita-ai/iulita/internal/skill/shellexec"
	"github.com/iulita-ai/iulita/internal/skill/skillinfo"
	"github.com/iulita-ai/iulita/internal/skill/slack"
	"github.com/iulita-ai/iulita/internal/skill/slackpost"
	"github.com/iulita-ai/iulita/internal/skill/tasks"
	"github.com/iulita-ai/iulita/internal/skill/todoist"
	"github.com/iulita-ai/iulita/internal/skill/tokenusage"
	"github.com/iulita-ai/iulita/internal/skill/translate"
	"github.com/iulita-ai/iulita/internal/skill/weather"
	"github.com/iulita-ai/iulita/internal/skill/webfetch"
	"github.com/iulita-ai/iulita/internal/skill/websearch"
)

func diagnosticBuiltinFixtures() []skill.Skill {
	tools := make([]skill.Skill, 0, 44+len(mcp.Actions)+7)
	tools = append(tools, &askuser.Skill{}, &craft.SearchSkill{}, &craft.ReadSkill{}, &craft.WriteSkill{}, &craft.TasksSkill{}, &datetime.Skill{}, &delegate.Skill{}, &diagnose.Skill{}, &diagnosticplan.Skill{}, &directives.Skill{}, &exchange.Skill{}, &filesummary.Skill{}, &geolocation.Skill{}, &google.MailSkill{}, &google.CalendarSkill{}, &google.ContactsSkill{}, &google.TasksSkill{}, &google.AuthSkill{}, &httpfetch.Skill{}, &httpfetch.Attachment{}, &insights.ListInsightsSkill{}, &insights.DismissInsightSkill{}, &insights.PromoteInsightSkill{}, &locale.Skill{}, &memory.RememberSkill{}, &memory.RecallSkill{}, &memory.ForgetSkill{}, &orchestrate.Skill{}, &pdfreader.Skill{}, &reminders.Skill{}, &schedule.Skill{}, &sessionsearch.Skill{}, &sharelocation.Skill{}, &shellexec.Skill{}, &skillinfo.Skill{}, &slack.SearchSkill{}, &slackpost.PostSkill{}, &tasks.Skill{}, &todoist.Skill{}, &tokenusage.TokenStatsSkill{}, &translate.Skill{}, &weather.Skill{}, &webfetch.Skill{}, &websearch.Skill{})
	for _, action := range mcp.Actions {
		tools = append(tools, mcp.New(nil, action))
	}
	for _, action := range []string{"exec", "chain", "status", "cancel", "files", "background", "runbook"} {
		tools = append(tools, remoteaccess.New(nil, action))
	}
	return tools
}

func TestAllBuiltinSchemasHaveReviewedActionCoverage(t *testing.T) {
	registry := skill.NewRegistry()
	actions := 0
	for _, tool := range diagnosticBuiltinFixtures() {
		registry.Register(tool)
		descriptor, ok := skill.ReviewedDiagnosticDescriptor(tool.Name())
		if !ok {
			t.Fatalf("missing %s", tool.Name())
		}
		actions += len(descriptor.Actions)
		for _, action := range descriptor.Actions {
			if action.Normalizer == "" || len(action.Checks) == 0 || action.Replay == "" || action.ActiveLimit == "" || (len(action.Repairs) == 0 && action.RecoveryLimit == "") {
				t.Fatalf("incomplete levels for %s/%s", tool.Name(), action.Action)
			}
			if action.Level == skill.DiagnosticVerified && (action.Verifier == "" || action.VerificationScope == "") {
				t.Fatalf("missing bounded verifier %s/%s", tool.Name(), action.Action)
			}
			if action.Level != skill.DiagnosticVerified && action.PostconditionLimit == "" {
				t.Fatalf("missing unsupported reason %s/%s", tool.Name(), action.Action)
			}
		}
	}
	if err := registry.ValidateDiagnosticCoverage(); err != nil {
		t.Fatal(err)
	}
	coverage := registry.DiagnosticCoverage()
	if coverage.MissingBuiltinContracts != 0 || coverage.LegacyUnclassified != 0 || coverage.BuiltinActions != actions {
		t.Fatalf("wrong denominators: %+v", coverage)
	}
	t.Logf("%d concrete builtin registrations, %d reviewed action rows; verified=%d native_outcome=%d", coverage.Registered, actions, coverage.VerifiedActions, coverage.NativeOutcomeActions)
}

func TestBuiltinSourceCensusCannotSilentlyOutgrowContracts(t *testing.T) {
	names := map[string]bool{}
	for _, tool := range diagnosticBuiltinFixtures() {
		names[tool.Name()] = true
	}
	methods := map[string]map[string]bool{}
	literalNames := map[string]string{}
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, parseErr := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if parseErr != nil {
			return parseErr
		}
		for _, decl := range file.Decls {
			function, ok := decl.(*ast.FuncDecl)
			if !ok || function.Recv == nil || len(function.Recv.List) != 1 {
				continue
			}
			receiver := function.Recv.List[0].Type
			if star, pointer := receiver.(*ast.StarExpr); pointer {
				receiver = star.X
			}
			id, ok := receiver.(*ast.Ident)
			if !ok {
				continue
			}
			key := filepath.Dir(path) + "/" + id.Name
			if methods[key] == nil {
				methods[key] = map[string]bool{}
			}
			methods[key][function.Name.Name] = true
			if function.Name.Name == "Name" && function.Body != nil && len(function.Body.List) == 1 {
				returned, ok := function.Body.List[0].(*ast.ReturnStmt)
				if !ok || len(returned.Results) != 1 {
					continue
				}
				literal, ok := returned.Results[0].(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					continue
				}
				name, unquoteErr := strconv.Unquote(literal.Value)
				if unquoteErr != nil {
					return unquoteErr
				}
				literalNames[key] = name
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for receiver, name := range literalNames {
		if !methods[receiver]["Execute"] || !methods[receiver]["InputSchema"] {
			continue
		}
		if _, ok := skill.ReviewedDiagnosticDescriptor(name); !ok {
			t.Errorf("new concrete builtin %s (%s) lacks contract", name, receiver)
		}
		// The new diagnostic plan tool is owned by a separate bootstrap fixture.
		if !names[name] {
			t.Errorf("new concrete builtin %s absent from real-schema fixture", name)
		}
	}
	// Schema bytes are never runtime input or authority; the original object stays registered.
	original := diagnosticBuiltinFixtures()[0]
	registry := skill.NewRegistry()
	registry.Register(original)
	registered, ok := registry.Registered(original.Name())
	if !ok || registered != original {
		t.Fatal("inventory replaced the original object")
	}
	if _, err := json.Marshal(registry.DiagnosticInventory()); err != nil {
		t.Fatal(err)
	}
}
