package contextview

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

var (
	diffStat   = regexp.MustCompile(`^\s*\d+ files? changed(, |$)`)
	diagnostic = regexp.MustCompile(`(?i)(^\s*(--- FAIL:|FAIL\b|FAILED\b|✗|× |panic:|fatal:|error[: ]|exception:|caused by:|assertionerror\b|traceback \()|: (?:error|fatal error|undefined|expected|cannot|got |assertion)|\.[a-z0-9]+:\d+(:\d+)?: )`)
)

// Diff points to later files and hunks and prioritizes the final --stat total.
// The numbers are spool lines, not source locations.
func Diff(text string, first, budget int) string {
	if len(text) > MaxSource || budget < 64 {
		return ""
	}
	var files, hunks []string
	var stat string
	i := 0
	for s := range strings.SplitSeq(text, "\n") {
		i++
		if i < first || len(s) > 240 || !printable(s) {
			continue
		}
		switch {
		case diffStat.MatchString(s):
			stat = strings.TrimSpace(s)
		case strings.HasPrefix(s, "diff --git ") && len(files) < 12:
			files = append(files, fmt.Sprintf("%d:%s", i, strings.TrimPrefix(s, "diff --git ")))
		case strings.HasPrefix(s, "@@ ") && len(hunks) < 6:
			hunks = append(hunks, fmt.Sprintf("%d:%s", i, s))
		}
	}
	items := files
	if len(items) == 0 {
		items = hunks
	}
	if stat != "" {
		items = append([]string{stat}, items...)
	}
	return labels("later in diff", items, budget)
}

// Diagnostics rescues failure details lost when a filter keeps the tail of a
// long build or test run. Only quote already scrubbed, printable, short lines.
func Diagnostics(text, visible string, budget int) string {
	if len(text) > 2*MaxSource || budget < 64 {
		return ""
	}
	seen := make(map[string]bool)
	for line := range strings.SplitSeq(visible, "\n") {
		if line = strings.TrimSpace(line); len(line) > 0 && len(line) <= 240 {
			seen[line] = true
		}
	}
	var items []string
	for line := range strings.SplitSeq(text, "\n") {
		s := strings.TrimSpace(line)
		if len(s) == 0 || len(s) > 240 || seen[s] || !diagnostic.MatchString(s) || !printable(s) {
			continue
		}
		seen[s] = true
		items = append(items, s)
		if len(items) == 6 {
			break
		}
	}
	return labels("earlier diagnostics", items, budget)
}

func printable(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) && r != '\t' }) < 0
}

func labels(title string, items []string, budget int) string {
	var b strings.Builder
	b.WriteByte('[')
	b.WriteString(title)
	wrote := false
	for _, s := range items {
		if b.Len()+len(s)+4 > budget {
			continue
		}
		if wrote {
			b.WriteString(" | ")
		} else {
			b.WriteString(": ")
		}
		b.WriteString(s)
		wrote = true
	}
	if !wrote {
		return ""
	}
	b.WriteByte(']')
	return b.String()
}
