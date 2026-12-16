package skill

import "regexp"

var triggerSource = regexp.MustCompile("(?i)https?://[^\\s<>]+|«[^»\\n]*»|“[^”\\n]*”|\"[^\"\\n]*\"|`[^`\\n]*`")

// TriggerText excludes examples and link paths from substring force triggers.
// Use only after AuthoredIntentText. Tools still receive the original arguments.
func TriggerText(authored string) string {
	return triggerSource.ReplaceAllString(authored, " ")
}
