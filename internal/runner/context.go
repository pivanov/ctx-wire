package runner

import (
	"strings"
	"unicode/utf8"

	"ctx-wire/internal/contextview"
	"ctx-wire/internal/filter"
)

// Keep hints off stdout, and spend at most a fifth of the original saving.
// Only use a clean, single-stream head cut for line-addressed navigation.
func contextHint(f *filter.CompiledFilter, cut *filter.HeadCut, rawOut, rawErr, visible string, failed bool, saving int) string {
	budget := min(saving/5, 768)
	if budget < 64 || f == nil || !f.Builtin || !filter.AutomaticLevel() {
		return ""
	}
	if failed {
		return contextview.Diagnostics(rawOut+"\n"+rawErr, visible, budget)
	}
	if cut == nil {
		return ""
	}
	switch f.Name {
	case "cat", "nl":
		return contextview.Outline(rawOut, cut.Shown+1, cut.Total, budget)
	case "git-diff":
		return contextview.Diff(rawOut, cut.Shown+1, budget)
	}
	return ""
}

// A truncation warning and recovery command cost roughly 96 bytes. If
// keeping every match is as cheap, skip the spool entirely. Never undo a
// line-width or byte ceiling, synthetic output or a user-supplied filter.
func cheapWholeOutput(f *filter.CompiledFilter, rawOut, rawErr, out, errOut string) bool {
	switch f.Name {
	case "rg", "grep", "cat", "nl", "git-diff":
	default:
		return false
	}
	total := len(rawOut) + len(rawErr)
	if total > len(out)+len(errOut)+96 {
		return false
	}
	if head, tail, enabled := passthroughCeiling(); enabled && total > head+tail {
		return false
	}
	if strings.ContainsAny(rawOut, "\x1b\x00") || !utf8.ValidString(rawOut) || rawErr != errOut {
		return false
	}
	if width := f.LineWidth(); width > 0 {
		for line := range strings.SplitSeq(rawOut, "\n") {
			if utf8.RuneCountInString(line) > width {
				return false
			}
		}
	}
	return true
}
