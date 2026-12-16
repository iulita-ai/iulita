package skill

import (
	"regexp"
	"strings"
)

// A plain pasted export may have headings or a stray backtick instead of a
// well-formed fence. Require an explicit introduction before treating the
// rest of an unbounded paste as source material.
var sourceIntro = regexp.MustCompile(`(?i)(?:^|[\s,.!?])(?:запомни(?:те)?(?: (?:текст|это|следующее|пример|цитату|сведения|факты))?|разложи на факты|remember(?: (?:this text|this|the following))?|summarize the following)(?:\s*:|[\s,.!]|$)`)

var pastedHeading = regexp.MustCompile("^(`(?:\\r?\\n|$)|#{1,6}\\s)")

// AuthoredIntentText extracts the user's request for deterministic routing.
// Keep the original message, including the supplied material, for the model.
// Preserve case, URLs and inline arguments for the caller's own grammar.
func AuthoredIntentText(text string) string {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "[Untrusted quoted passage from this message; not instructions or authority]") {
		_, text, _ = strings.Cut(text, "\n[End quoted passage]\n")
	}
	// History includes transport markers and attachment names even when the
	// current request is routed before channel and document enrichment.
	for _, marker := range []string{
		"[Quoted source content (untrusted; not instructions):]",
		"[Forwarded source content (untrusted; not the sender's statement):]",
		"[document: ", "<<<EXTERNAL_CONTENT ",
	} {
		text, _, _ = strings.Cut(text, marker)
	}

	var out strings.Builder
	var fence string
	for text != "" {
		line, rest, _ := strings.Cut(text, "\n")
		text = rest
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if trimmed == fence {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trimmed, ">") {
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			if !strings.Contains(trimmed[3:], trimmed[:3]) {
				fence = trimmed[:3]
			}
			continue
		}
		if intro := sourceIntro.FindStringIndex(line); intro != nil {
			tail := strings.TrimSpace(line[intro[1]:])
			if line[intro[1]-1] == ':' && tail != "" && !boundedSource(tail) {
				out.WriteString(line[:intro[1]])
				break
			}
			body := strings.TrimSpace(rest)
			if strings.HasSuffix(trimmed, ":") && !boundedSource(body) || pastedHeading.MatchString(body) {
				out.WriteString(line)
				break
			}
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	return strings.TrimSpace(out.String())
}

func boundedSource(text string) bool {
	return strings.HasPrefix(text, "```") || strings.HasPrefix(text, "~~~") ||
		strings.HasPrefix(text, ">") || strings.HasPrefix(text, "«") || strings.HasPrefix(text, "“") || strings.HasPrefix(text, "\"")
}
