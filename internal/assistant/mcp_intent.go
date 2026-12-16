package assistant

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/skill"
)

var (
	mcpInvocationVerbs = []string{"вызови", "вызвать", "выполни", "выполнить", "запусти", "call", "invoke", "execute", "run"}
	mcpInlineSource    = regexp.MustCompile("«[^»\\n]*»|“[^”\\n]*”|\"[^\"\\n]*\"|`[^`\\n]*`")
	mcpIdentifier      = regexp.MustCompile(`^[\pL\pN_.-]+$`)
	mcpToken           = regexp.MustCompile(`[\pL\pM\pN_]+(?:[.-][\pL\pM\pN_]+)*`)
	mcpClauseBreak     = regexp.MustCompile(`[.!?]\s+|[;\n]+|(?:,\s*|\s+(?:и|а|and)\s+)(?:(?:и|а|and)\s+)?(?:(?:затем|потом|then)\s+)?` +
		`((?:подключи|переподключи|отключи|обнови|вызови|выполни|запусти|проверь|найди|покажи|получи|объясни|не|connect|reconnect|disconnect|refresh|call|invoke|execute|run|check|find|search|show|get|explain|don't)(?:[\s,:]|$))`)
	mcpRunPrevious = regexp.MustCompile(`^(?:(?:затем|потом|then) )?(?:выполни|запусти|вызови|execute|run|invoke|call)(?: (?:только |only )?(?:его|её|поиск|этот инструмент|it|the search|that tool|this tool))?[.!?]*$`)
)

// mcpRequirement uses only the authored request, never link excerpts or
// conversation claims. A mention and an unrelated verb in different clauses
// must not combine to impose an execution requirement.
func (a *Assistant) mcpRequirement(ctx context.Context, message string, tools []llm.ToolDefinition) string {
	available := map[string]bool{}
	for _, tool := range tools {
		available[tool.Name] = true
	}
	if !available["mcp_connections"] {
		return ""
	}
	text := strings.ToLower(skill.AuthoredIntentText(message))
	if text == "" || explicitTranslationText(text) {
		return ""
	}
	// Preserve a quoted identifier in "call `mcp_call_tool`", but do not
	// execute the example in "remember «connect MCP»".
	text = mcpInlineSource.ReplaceAllStringFunc(text, func(span string) string {
		id := strings.Trim(span, "`«»“”\"")
		if mcpIdentifier.MatchString(id) {
			return id
		}
		return " "
	})
	text = urlRegex.ReplaceAllString(text, " ")
	clauses := strings.Split(mcpClauseBreak.ReplaceAllString(text, "\n$1"), "\n")
	// At most one owner-scoped catalog lookup, and only for an action.
	catalog := sync.OnceValues(func() ([]string, []string) {
		s, _ := a.registry.Get("mcp_connections")
		if source, ok := s.(interface {
			MCPGroundingNames(context.Context) (connections, tools []string)
		}); ok {
			return source.MCPGroundingNames(ctx)
		}
		return nil, nil
	})
	var required string
	for i, clause := range clauses {
		var next string
		if i+1 < len(clauses) {
			next = strings.TrimSpace(clauses[i+1])
		}
		need := mcpClauseRequirement(strings.TrimSpace(clause), next, available, catalog)
		if isMCPInvocation(need) || need == "invocation" {
			return need
		}
		if need != "" && (required == "" || need == "connect" || need == "mcp_connection_action") {
			required = need
		}
	}
	return required
}

func mcpClauseRequirement(text, next string, available map[string]bool, catalog func() ([]string, []string)) string {
	for _, prefix := range []string{"пожалуйста, ", "пожалуйста ", "please "} {
		text = strings.TrimPrefix(text, prefix)
	}
	for _, prefix := range []string{"как ", "что ", "почему ", "объясни ", "не ", "покажи как ", "покажи, как ", "проверь, как ", "покажи пример ", "пример:", "how ", "what ", "why ", "explain ", "do not ", "don't ", "show me how ", "example:"} {
		if strings.HasPrefix(text, prefix) {
			return ""
		}
	}
	// Keep dots, hyphens, digits and underscores inside names. A substring
	// of a hostname or a different catalog identifier is never a match.
	words := mcpToken.FindAllString(text, -1)
	if len(words) == 0 {
		return ""
	}
	seen := make(map[string]bool, len(words))
	for _, word := range words {
		seen[word] = true
	}
	has := func(options ...string) bool {
		for _, option := range options {
			if seen[option] {
				return true
			}
		}
		return false
	}
	requested := ""
	for _, name := range []string{"mcp_call_tool", "mcp_read_resource", "mcp_get_prompt", "mcp_connection_action", "mcp_search_tools", "mcp_describe_tool", "mcp_connections", "mcp_resources", "mcp_prompts", "mcp_execution_status", "mcp_setup_link", "mcp_connection_draft", "mcp_cancel"} {
		if available[name] && seen[name] {
			requested = name
			break
		}
	}
	connect := has("подключи", "переподключи", "connect", "reconnect") ||
		has("можешь", "можете") && has("подключить", "переподключить")
	execute := has(mcpInvocationVerbs...)
	direct := requested != "" && (strings.TrimRight(text, ".!?") == requested || strings.HasPrefix(text, requested+":"))
	if !direct && !connect && !execute && !has("проверь", "найди", "покажи", "получи", "отключи", "обнови", "check", "find", "search", "show", "get", "disconnect", "refresh") {
		return ""
	}
	if isMCPInvocation(requested) || requested == "mcp_connection_action" {
		return requested
	}
	relevant := requested != "" || has("mcp", "mcp-сервер", "mcp-server")
	namedCapability := false
	if !relevant || requested == "mcp_search_tools" || requested == "mcp_describe_tool" {
		connections, capabilities := catalog()
		for _, label := range connections {
			if namesMCPConnection(words, label) {
				relevant = true
				break
			}
		}
		for _, capability := range capabilities {
			name := strings.ToLower(strings.TrimSpace(capability))
			// A generic capability named "search" must not double as the
			// verb in "search for flights". Require a distinct call target.
			if seen[name] && (strings.ContainsAny(name, "_.-") || callsMCPName(words, name)) {
				namedCapability = true
				break
			}
		}
	}
	if !relevant && !namedCapability {
		return ""
	}
	if available["mcp_setup_link"] && requested == "" && asksForMCPLogin(text) {
		return "mcp_setup_link"
	}
	// A metadata lookup followed by an explicit "run it" still requires
	// execution. A different follow-up, such as "run a timer", does not.
	if namedCapability && mcpRunPrevious.MatchString(next) {
		return "invocation"
	}
	if requested != "" && (direct || callsMCPName(words, requested)) {
		return requested
	}
	if execute && (requested == "" || namedCapability) {
		return "invocation"
	}
	if requested != "" {
		return requested
	}
	if connect {
		return "connect"
	}
	if has("отключи", "обнови", "disconnect", "refresh") {
		return "mcp_connection_action"
	}
	if has("каталог", "инструмент", "инструменты", "подключения", "catalog", "tools", "connections") || has("проверь", "check") {
		return "metadata"
	}
	return "invocation"
}

// Match a complete connection label, including multi-word labels. A
// reference such as "search for articles about SimAtlas" is not a request
// to use the account.
func namesMCPConnection(words []string, label string) bool {
	name := mcpToken.FindAllString(strings.ToLower(label), -1)
	if len(name) == 0 {
		return false
	}
	for i := 0; i+len(name) <= len(words); i++ {
		if i > 0 && (words[i-1] == "about" || words[i-1] == "про" || words[i-1] == "о") {
			continue
		}
		if slices.Equal(words[i:i+len(name)], name) {
			return true
		}
	}
	return false
}

func callsMCPName(words []string, name string) bool {
	for i, word := range words {
		if word != name || i == 0 {
			continue
		}
		prev := i - 1
		if prev > 0 && (words[prev] == "инструмент" || words[prev] == "tool") {
			prev--
		}
		if slices.Contains(mcpInvocationVerbs, words[prev]) {
			return true
		}
	}
	return false
}
