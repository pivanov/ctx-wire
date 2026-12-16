// Package learn mines local Claude Code and Codex transcripts for repeated CLI mistakes:
// a command that failed, followed shortly by a corrected command that worked. It
// turns those into deduplicated correction rules the agent can be reminded of
// (written to .claude/rules/cli-corrections.md). It is read-only against
// transcripts and scrubs every command and error snippet before it is shown or
// persisted, so secrets never leak into a report or a rules file.
package learn

import (
	"time"

	"ctx-wire/internal/gain"
	"ctx-wire/internal/transcript"
)

// maxOutputSample bounds how much tool-result text is retained per command. It
// is plenty to classify an error and far below a runaway transcript line.
const maxOutputSample = 4 << 10

// Execution is a scrubbed command and its paired result.
type Execution = transcript.Exec

// Options controls a learn scan. ClaudeDirs and Project mirror discover so the
// scan can be scoped to the current project's sessions.
type Options struct {
	Since          time.Time
	Project        string // absolute project root; "" scans every project
	ClaudeDirs     []string
	CodexDir       string
	MinOccurrences int // minimum times a correction must recur to be reported (default 1)
}

// Report is the analyzed result: deduplicated correction rules plus scan
// coverage for an honest summary.
type Report struct {
	Rules    []CorrectionRule
	Files    int // transcript files scanned
	Sessions int // sessions with at least one command
	Pairs    int // raw correction pairs before aggregation
}

// Analyze scans the configured transcripts and returns correction rules.
func Analyze(opts Options) (*Report, error) {
	rep := &Report{}
	var pairs []CorrectionPair
	scan := transcript.Options{
		Since: opts.Since, Project: opts.Project, ClaudeDirs: opts.ClaudeDirs,
		CodexDir: opts.CodexDir, MaxOutput: maxOutputSample,
	}
	transcript.WalkSessions(scan, func(session []Execution) {
		rep.Files++
		if len(session) == 0 {
			return
		}
		rep.Sessions++
		for i := range session {
			session[i].Command = gain.StripRunPrefix(session[i].Command)
		}
		pairs = append(pairs, findCorrections(session)...)
	})
	rep.Pairs = len(pairs)
	rep.Rules = aggregate(pairs, opts.MinOccurrences)
	return rep, nil
}
