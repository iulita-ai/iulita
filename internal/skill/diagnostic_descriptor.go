package skill

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

// DiagnosticLevel identifies the strongest reviewed observation contract, not live health.
type DiagnosticLevel string

const (
	// DiagnosticTechnical observes only execution lifecycle and unverified outcomes.
	DiagnosticTechnical DiagnosticLevel = "technical_only"
	// DiagnosticTyped reports native failure categories without claiming a postcondition.
	DiagnosticTyped DiagnosticLevel = "typed_failure"
	// DiagnosticNative preserves a native operation's explicit semantic outcome.
	DiagnosticNative DiagnosticLevel = "native_outcome"
	// DiagnosticVerified proves only the action's declared verification scope.
	DiagnosticVerified DiagnosticLevel = "verified_postcondition"
)

// DiagnosticAction describes one reviewed, host-defined action and its limits.
type DiagnosticAction struct {
	Action             string                        `json:"action"`
	Level              DiagnosticLevel               `json:"coverage"`
	Effect             diagnostics.EffectKind        `json:"effect"`
	DispatchScope      string                        `json:"dispatch_scope"`
	VerificationScope  diagnostics.VerificationScope `json:"verification_scope,omitempty"`
	Normalizer         string                        `json:"normalizer_revision"`
	Verifier           string                        `json:"verifier_revision,omitempty"`
	Replay             string                        `json:"replay_policy"`
	Checks             []string                      `json:"check_ids"`
	Repairs            []string                      `json:"repair_ids"`
	ActiveLimit        string                        `json:"active_limit,omitempty"`
	PostconditionLimit string                        `json:"postcondition_limit,omitempty"`
	RecoveryLimit      string                        `json:"recovery_limit,omitempty"`
}

// DiagnosticDescriptor is immutable reviewed host metadata, never a remote manifest.
type DiagnosticDescriptor struct {
	Revision      string             `json:"revision"`
	Family        diagnostics.Family `json:"family"`
	ActionField   string             `json:"action_field,omitempty"`
	DefaultAction string             `json:"default_action,omitempty"`
	Actions       []DiagnosticAction `json:"actions"`
}

type diagnosticNativeAvailability interface {
	NativeAvailable(context.Context, string) bool
}

// DiagnosticInventoryFor filters runtime coverage by the authenticated caller's
// existing local availability and role. It performs no health probe or network
// request and never lists another owner's connection or remote capability.
func (r *Registry) DiagnosticInventoryFor(ctx context.Context, owner, role string) []DiagnosticTool {
	if r == nil || owner == "" || ctx.Err() != nil {
		return nil
	}
	items := r.DiagnosticInventory()
	out := make([]DiagnosticTool, 0, len(items))
	for i := range items {
		item := items[i]
		if !item.Builtin && role != "admin" {
			continue
		}
		if role != "admin" && item.Tool == "token_stats" {
			continue
		}
		original, exists := r.Registered(item.Tool)
		if !exists {
			continue
		}
		if available, ok := original.(diagnosticNativeAvailability); ok && item.Builtin {
			if item.State != "disabled" && !available.NativeAvailable(ctx, owner) {
				item.State = "unavailable"
			}
		} else if role != "admin" && item.State == "unconfigured" {
			// Global capability flags can reflect another owner's server key.
			// Without a reviewed owner lookup report unknown, not that fact.
			item.State = "unknown"
		}
		if role != "admin" {
			switch item.Tool {
			case "skills":
				actions := item.Descriptor.Actions[:0]
				for j := range item.Descriptor.Actions {
					a := item.Descriptor.Actions[j]
					if a.Action == "list" {
						actions = append(actions, a)
					}
				}
				item.Descriptor.Actions = actions
			case "google_auth":
				// Global OAuth setup and credential-file metadata are operator
				// configuration. Only this owner's account listing is relevant.
				actions := item.Descriptor.Actions[:0]
				for j := range item.Descriptor.Actions {
					a := item.Descriptor.Actions[j]
					if a.Action == "list_accounts" {
						actions = append(actions, a)
					}
				}
				item.Descriptor.Actions = actions
			}
		}
		out = append(out, item)
	}
	return out
}

// DiagnosticTool includes every runtime binding, including disabled and unconfigured tools.
type DiagnosticTool struct {
	Tool       string               `json:"tool"`
	Binding    string               `json:"binding"`
	Builtin    bool                 `json:"builtin"`
	State      string               `json:"state"`
	Reviewed   bool                 `json:"reviewed"`
	Descriptor DiagnosticDescriptor `json:"descriptor"`
}

type diagnosticDefinition struct {
	family        diagnostics.Family
	field         string
	defaultAction string
	reads         string
	writes        string
	singleWrite   bool
	opaque        bool
	local         bool
}

// The table is code-reviewed independently from input schemas. A new enum or
// native action cannot silently inherit a verifier just because it is a read.
var diagnosticDefinitions = map[string]diagnosticDefinition{
	"ask_user":          {family: diagnostics.FamilyLocal, reads: "", local: true},
	"datetime":          {family: diagnostics.FamilyLocal, reads: "", local: true},
	"exchange_rate":     {family: diagnostics.FamilyWeather, reads: ""},
	"geolocation":       {family: diagnostics.FamilyWeather, field: "action", defaultAction: "ip", reads: "ip,geocode"},
	"weather":           {family: diagnostics.FamilyWeather, reads: ""},
	"share_location":    {family: diagnostics.FamilyDelivery, writes: "", singleWrite: true},
	"reminders":         {family: diagnostics.FamilyScheduler, field: "action", reads: "list", writes: "create,delete", local: true},
	"directives":        {family: diagnostics.FamilyStorage, field: "action", reads: "get", writes: "set,clear", local: true},
	"schedule":          {family: diagnostics.FamilyScheduler, field: "action", reads: "list", writes: "create,pause,resume,delete", local: true},
	"set_language":      {family: diagnostics.FamilyLocal, writes: "", singleWrite: true, local: true},
	"remember":          {family: diagnostics.FamilyStorage, writes: "", singleWrite: true, local: true},
	"recall":            {family: diagnostics.FamilyStorage, reads: "", local: true},
	"forget":            {family: diagnostics.FamilyStorage, writes: "", singleWrite: true, local: true},
	"session_search":    {family: diagnostics.FamilyStorage, reads: "", local: true},
	"list_insights":     {family: diagnostics.FamilyStorage, reads: "", local: true},
	"dismiss_insight":   {family: diagnostics.FamilyStorage, writes: "", singleWrite: true, local: true},
	"promote_insight":   {family: diagnostics.FamilyStorage, writes: "", singleWrite: true, local: true},
	"websearch":         {family: diagnostics.FamilyHTTP, reads: ""},
	"webfetch":          {family: diagnostics.FamilyHTTP, reads: ""},
	"http_request":      {family: diagnostics.FamilyHTTP, reads: "", opaque: true},
	"http_attachment":   {family: diagnostics.FamilyHTTP, writes: "", singleWrite: true, local: true},
	"shell_exec":        {family: diagnostics.FamilyLocal, writes: "", singleWrite: true, opaque: true},
	"craft_search":      {family: diagnostics.FamilyCraft, reads: ""},
	"craft_read":        {family: diagnostics.FamilyCraft, reads: ""},
	"craft_write":       {family: diagnostics.FamilyCraft, writes: "", singleWrite: true},
	"craft_tasks":       {family: diagnostics.FamilyCraft, field: "action", reads: "list", writes: "create,complete"},
	"google_mail":       {family: diagnostics.FamilyGoogle, field: "action", reads: "unread,search,read,summary"},
	"google_calendar":   {family: diagnostics.FamilyGoogle, field: "action", reads: "today,tomorrow,week,search,event"},
	"google_contacts":   {family: diagnostics.FamilyGoogle, field: "action", reads: "search,birthdays,detail"},
	"google_tasks":      {family: diagnostics.FamilyGoogle, field: "action", reads: "lists,list", writes: "create,complete,delete"},
	"google_auth":       {family: diagnostics.FamilyGoogle, field: "action", defaultAction: "status", reads: "status,list_accounts,get_config", writes: "upload_credentials,set_credentials_file,set_scopes", local: true},
	"slack_search":      {family: diagnostics.FamilySlack, field: "mode", defaultAction: "search", reads: "search,history,replies"},
	"slack_post":        {family: diagnostics.FamilySlack, writes: "", singleWrite: true},
	"todoist":           {family: diagnostics.FamilyTasks, field: "action", reads: "list,get,completed,completed_by_due_date,filter,projects,archived_projects,project_collaborators,sections,labels,search_labels,comments", writes: "create,update,complete,reopen,delete,move,quick_add,create_project,update_project,delete_project,archive_project,unarchive_project,create_section,update_section,delete_section,create_label,update_label,delete_label,add_comment,update_comment,delete_comment"},
	"tasks":             {family: diagnostics.FamilyTasks, field: "action", defaultAction: "overview", reads: "overview,list", writes: "create,complete,provider", opaque: true},
	"translate":         {family: diagnostics.FamilyLLM, reads: ""},
	"delegate":          {family: diagnostics.FamilyAgent, reads: "", opaque: true},
	"orchestrate":       {family: diagnostics.FamilyAgent, writes: "", singleWrite: true, opaque: true},
	"pdf_read":          {family: diagnostics.FamilyMedia, reads: "", local: true},
	"file_summarize":    {family: diagnostics.FamilyMedia, reads: "", opaque: true},
	"token_stats":       {family: diagnostics.FamilyLocal, reads: "", local: true},
	"skills":            {family: diagnostics.FamilyLocal, field: "action", defaultAction: "list", reads: "list,list_config,get_config,search_external,list_external", writes: "enable,disable,set_config,install_external,uninstall_external,update_external", local: true},
	"diagnostic_plan":   {family: diagnostics.FamilyDiagnostic, field: "action", reads: "status", writes: "propose,execute,cancel", local: true, opaque: true},
	"diagnose":          {family: diagnostics.FamilyDiagnostic, field: "action", defaultAction: "summary", reads: "summary,operation,recent,capabilities", local: true},
	"remote_exec":       {family: diagnostics.FamilySSH, writes: "", singleWrite: true, opaque: true},
	"remote_chain":      {family: diagnostics.FamilySSH, writes: "", singleWrite: true, opaque: true},
	"remote_status":     {family: diagnostics.FamilySSH, reads: "", local: true},
	"remote_cancel":     {family: diagnostics.FamilySSH, writes: "", singleWrite: true, opaque: true},
	"remote_files":      {family: diagnostics.FamilySSH, field: "operation", reads: "file_get,file_stat", writes: "file_put", opaque: true},
	"remote_background": {family: diagnostics.FamilySSH, field: "operation", reads: "background_status", writes: "background_install,background_start,background_cancel", opaque: true},
	"remote_runbook":    {family: diagnostics.FamilySSH, writes: "", singleWrite: true, opaque: true},
}

func init() {
	for _, action := range []string{"connections", "setup_link", "connection_draft", "connection_action", "search_tools", "describe_tool", "call_tool", "resources", "read_resource", "prompts", "get_prompt", "execution_status", "cancel"} {
		definition := diagnosticDefinition{family: diagnostics.FamilyMCP, writes: "", singleWrite: true, opaque: true}
		switch action {
		case "connections", "setup_link", "search_tools", "describe_tool", "resources", "prompts", "execution_status":
			definition.reads, definition.writes, definition.opaque, definition.local, definition.singleWrite = "", "none", false, true, false
		case "read_resource", "get_prompt":
			definition.reads, definition.writes, definition.opaque, definition.singleWrite = "", "none", false, false
		}
		diagnosticDefinitions["mcp_"+action] = definition
	}
}

// ReviewedDiagnosticDescriptor returns a copy of one explicitly reviewed builtin contract.
func ReviewedDiagnosticDescriptor(name string) (DiagnosticDescriptor, bool) {
	d, ok := diagnosticDefinitions[name]
	if !ok {
		return DiagnosticDescriptor{}, false
	}
	switch name {
	case "craft_read":
		d.field, d.reads = "@craft_read", "list_folders,list_documents,read_document"
	case "craft_write":
		d.field, d.writes = "@craft_write", "create,append"
	case "file_summarize":
		d.field, d.reads, d.writes, d.opaque, d.local = "@file_summarize", "summarize", "save", false, true
	case "http_request":
		d.field, d.reads = "@http_request", "request,chain"
	case "mcp_connection_action":
		d.field, d.reads, d.writes = "action", "check", "connect,disconnect,reconnect,refresh_catalog"
	}
	descriptor := DiagnosticDescriptor{Revision: "builtin-diagnostics-v2", Family: d.family, ActionField: d.field, DefaultAction: d.defaultAction}
	add := func(actions string, write bool) {
		if actions == "none" {
			return
		}
		for _, action := range strings.Split(actions, ",") {
			if action == "" && d.field != "" {
				continue
			}
			a := DiagnosticAction{Action: action, Level: DiagnosticVerified, Effect: diagnostics.EffectNone, DispatchScope: "native_operation", VerificationScope: diagnostics.VerifyResourceReadback, Normalizer: "native-observation-v2", Verifier: "native-source-v2", Replay: "safe_read_bounded", Checks: []string{"journal_status", "tool_configuration"}, Repairs: []string{}, ActiveLimit: "no_registered_external_check", RecoveryLimit: "automatic_recovery_not_reviewed"}
			if write {
				a.Effect, a.VerificationScope, a.Replay = diagnostics.EffectRemoteWrite, diagnostics.VerifyProviderAck, "reconcile_first"
				if d.local {
					a.Effect, a.VerificationScope = diagnostics.EffectLocalWrite, diagnostics.VerifyAcceptancePredicate
				}
			}
			if d.opaque {
				a.Level, a.VerificationScope, a.Verifier, a.Replay = DiagnosticNative, "", "", "manual_only"
				a.PostconditionLimit = "opaque_business_postcondition_requires_native_verifier"
				if write {
					a.Effect = diagnostics.EffectUnknown
				}
			}
			if name == "craft_write" && action == "append" || name == "craft_tasks" && action == "complete" {
				a.VerificationScope, a.Effect, a.Replay = diagnostics.VerifyProtocolResponse, diagnostics.EffectUnknown, "manual_only"
				a.PostconditionLimit = "protocol_ack_does_not_verify_remote_resource_change"
			}
			if name == "tasks" && action != "provider" {
				a.Level, a.Verifier, a.PostconditionLimit = DiagnosticVerified, "task-provider-native-v1", ""
				a.VerificationScope = diagnostics.VerifyResourceReadback
				a.Effect = diagnostics.EffectNone
				if write {
					a.VerificationScope, a.Effect = diagnostics.VerifyProviderAck, diagnostics.EffectRemoteWrite
				}
			}
			switch name {
			case "shell_exec":
				a.Level, a.VerificationScope, a.Verifier = DiagnosticVerified, diagnostics.VerifyProtocolResponse, "local-process-exit-v1"
				a.PostconditionLimit = "process_exit_does_not_prove_command_business_goal"
			case "slack_post", "share_location":
				a.VerificationScope, a.Verifier = diagnostics.VerifyProviderAck, "native-delivery-ack-v1"
				a.PostconditionLimit = "provider_ack_does_not_prove_recipient_read"
			case "weather":
				a.Verifier = "weather-forecast-read-v1"
			case "geolocation":
				a.Verifier = "geolocation-response-v1"
			case "remember":
				a.Verifier = "memory-fact-persisted-v1"
			case "translate":
				a.VerificationScope, a.Verifier = diagnostics.VerifyAcceptancePredicate, "translation-accepted-v1"
			case "http_attachment":
				a.VerificationScope, a.Verifier = diagnostics.VerifyAcceptancePredicate, "attachment-staged-v1"
			case "file_summarize":
				a.VerificationScope, a.Verifier = diagnostics.VerifyAcceptancePredicate, "document-summary-accepted-v1"
				a.PostconditionLimit = "accepted_summary_is_not_independent_document_truth"
			case "ask_user":
				a.VerificationScope = diagnostics.VerifyAcceptancePredicate
				a.PostconditionLimit = "clarification_answer_does_not_grant_authority"
			case "http_request":
				a.Level, a.VerificationScope, a.Verifier = DiagnosticVerified, diagnostics.VerifyProtocolResponse, "http-response-v1"
				a.Effect, a.Replay = diagnostics.EffectUnknown, "manual_only"
			}
			switch d.family {
			case diagnostics.FamilyGoogle:
				if name != "google_auth" {
					a.Checks = append(a.Checks, "google_account_status")
					a.Repairs = append(a.Repairs, "oauth_refresh")
				}
			case diagnostics.FamilySlack:
				if name == "slack_search" {
					a.Checks = append(a.Checks, "slack_account_status")
					a.Repairs = append(a.Repairs, "oauth_refresh")
				}
			case diagnostics.FamilyMCP:
				if !d.opaque {
					a.Verifier = "mcp-control-read-v1"
					if name == "mcp_read_resource" || name == "mcp_get_prompt" {
						a.VerificationScope, a.Verifier = diagnostics.VerifyProviderAck, "mcp-protocol-ack-v1"
					}
				}
				switch name {
				case "mcp_connections", "mcp_connection_action":
					a.Checks = append(a.Checks, "mcp_connection_status", "mcp_connection_check")
					a.Repairs = []string{"oauth_refresh", "connection_reconnect"}
				case "mcp_execution_status":
					a.Checks = append(a.Checks, "mcp_execution_status")
					a.Repairs = []string{"reconcile_operation"}
				}
			case diagnostics.FamilySSH:
				if name == "remote_status" {
					a.Verifier = "ssh-snapshot-v1"
				}
				a.Checks = append(a.Checks, "ssh_route_status", "ssh_execution_status", "ssh_connectivity")
				a.Repairs = []string{"reconcile_operation"}
			case diagnostics.FamilyLLM:
				a.Checks = append(a.Checks, "model_profile_status")
			}
			if len(a.Repairs) > 0 {
				a.RecoveryLimit = "native_target_and_current_authority_required"
			}
			if d.family == diagnostics.FamilySSH {
				a.ActiveLimit = "reviewed_route_trust_identity_authority_and_budget_required"
			}
			if d.family == diagnostics.FamilyMCP {
				a.ActiveLimit = "external_checks_require_reviewed_cost_contract"
			}
			if name == "skills" && strings.HasSuffix(action, "_external") {
				a.Level, a.Verifier, a.VerificationScope = DiagnosticNative, "", ""
				a.PostconditionLimit = "external_runtime_business_semantics_not_host_verified"
				a.Replay = "manual_only"
			}
			descriptor.Actions = append(descriptor.Actions, a)
		}
	}
	// Single-action definitions represent exactly one of read/write; the empty
	// string is a real selector and must not accidentally create both rows.
	if d.field == "" {
		add("", d.singleWrite)
	} else {
		add(d.reads, false)
		add(d.writes, true)
	}
	sort.Slice(descriptor.Actions, func(i, j int) bool { return descriptor.Actions[i].Action < descriptor.Actions[j].Action })
	return descriptor, true
}

// DiagnosticActionFor selects only a reviewed action; model text cannot add an action.
func DiagnosticActionFor(tool string, input json.RawMessage) (DiagnosticAction, bool) {
	descriptor, ok := ReviewedDiagnosticDescriptor(tool)
	if !ok {
		return DiagnosticAction{}, false
	}
	actionName := descriptor.DefaultAction
	var fields map[string]json.RawMessage
	if len(input) > 0 && json.Unmarshal(input, &fields) != nil {
		return DiagnosticAction{}, false
	}
	boolField := func(name string) bool { var value bool; return json.Unmarshal(fields[name], &value) == nil && value }
	stringField := func(name string) string {
		var value string
		if json.Unmarshal(fields[name], &value) != nil {
			return ""
		}
		return value
	}
	switch descriptor.ActionField {
	case "@craft_read":
		actionName = "read_document"
		if boolField("list_folders") {
			actionName = "list_folders"
		} else if stringField("list_documents") != "" || stringField("document_id") == "" {
			actionName = "list_documents"
		}
	case "@craft_write":
		actionName = "create"
		if stringField("document_id") != "" {
			actionName = "append"
		}
	case "@file_summarize":
		actionName = "summarize"
		if boolField("save_to_facts") {
			actionName = "save"
		}
	case "@http_request":
		actionName = "request"
		if _, exists := fields["steps"]; exists {
			actionName = "chain"
		}
	case "":
	default:
		if raw, exists := fields[descriptor.ActionField]; exists {
			if json.Unmarshal(raw, &actionName) != nil {
				return DiagnosticAction{}, false
			}
		}
		// Native executors decode into structs. A differently cased alias
		// or a second null field must not turn a write into a reviewed read.
		if descriptor.ActionField == "action" && len(input) > 0 {
			var native struct {
				Action string `json:"action"`
			}
			native.Action = descriptor.DefaultAction
			if json.Unmarshal(input, &native) != nil || native.Action != actionName {
				return DiagnosticAction{}, false
			}
		}
		if tool == "geolocation" {
			switch strings.ToLower(strings.TrimSpace(stringField("action"))) {
			case "geocode":
				actionName = "geocode"
			case "":
				actionName = "ip"
				if strings.TrimSpace(stringField("query")) != "" && strings.TrimSpace(stringField("ip")) == "" {
					actionName = "geocode"
				}
			default:
				return DiagnosticAction{}, false
			}
		}
	}
	for i := range descriptor.Actions {
		if descriptor.Actions[i].Action == actionName {
			return descriptor.Actions[i], true
		}
	}
	return DiagnosticAction{}, false
}

// DiagnosticInventory snapshots every original runtime binding without invoking it.
func (r *Registry) DiagnosticInventory() []DiagnosticTool {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]DiagnosticTool, 0, len(r.skills))
	for name, original := range r.skills {
		item := DiagnosticTool{Tool: name, Builtin: r.builtins[name], Binding: fmt.Sprintf("%s:%d", r.instance, r.bindings[name]), State: "enabled"}
		if r.disabled[name] {
			item.State = "disabled"
		} else if !r.hasCapabilities(original) {
			item.State = "unconfigured"
		}
		if item.Builtin {
			item.Descriptor, item.Reviewed = ReviewedDiagnosticDescriptor(name)
		}
		if !item.Reviewed {
			item.Descriptor = DiagnosticDescriptor{Revision: "legacy-technical-v1", Family: diagnostics.FamilyLegacy, Actions: []DiagnosticAction{{Level: DiagnosticTechnical, Effect: diagnostics.EffectUnknown, DispatchScope: "legacy_invocation", Normalizer: "legacy-unverified-v1", Replay: "never", Checks: []string{}, Repairs: []string{}, ActiveLimit: "external_or_unreviewed_executor", PostconditionLimit: "semantic_outcome_unverified"}}}
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Tool < out[j].Tool })
	return out
}

// ValidateDiagnosticCoverage rejects missing builtin contracts or uncovered schema actions.
func (r *Registry) ValidateDiagnosticCoverage() error {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for name, original := range r.skills {
		if !r.builtins[name] {
			continue
		}
		descriptor, ok := ReviewedDiagnosticDescriptor(name)
		if !ok {
			return fmt.Errorf("builtin %s has no reviewed diagnostic descriptor", name)
		}
		covered := map[string]bool{}
		for i := range descriptor.Actions {
			covered[descriptor.Actions[i].Action] = true
		}
		if descriptor.ActionField == "" {
			continue
		}
		var schema struct {
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(original.InputSchema(), &schema); err != nil {
			return fmt.Errorf("builtin %s diagnostic schema: %w", name, err)
		}
		declared := schema.Properties[descriptor.ActionField].Enum
		if len(declared) == 0 {
			continue
		}
		allowed := make(map[string]bool, len(declared))
		for _, action := range declared {
			allowed[action] = true
			if !covered[action] {
				return fmt.Errorf("builtin %s action %s has no reviewed diagnostic contract", name, action)
			}
		}
		for action := range covered {
			if !allowed[action] && action != descriptor.DefaultAction {
				return fmt.Errorf("builtin %s diagnostic action %s absent from schema", name, action)
			}
		}
	}
	return nil
}

// ReviewedDiagnosticProof returns only a host-reviewed action's exact proof requirement.
// An opaque or unreviewed action cannot satisfy a verified mandatory-tool goal.
func ReviewedDiagnosticProof(tool string, input json.RawMessage) diagnostics.VerificationScope {
	action, ok := DiagnosticActionFor(tool, input)
	if !ok || action.Level != DiagnosticVerified {
		return ""
	}
	return action.VerificationScope
}
