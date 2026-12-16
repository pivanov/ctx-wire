// Package transcript pairs shell commands and results from local Claude Code
// and Codex session files. Only explicit analysis commands use these readers.
// Commands and output are scrubbed before clipping or leaving this package.
package transcript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"ctx-wire/internal/scrub"
)

// defaultMaxOutput bounds retained per-command output when Options.MaxOutput is
// 0. It is larger than learn's classify-only cap, because a drafter wants the
// noisy body, but still bounded so a runaway transcript line cannot blow up
// memory.
const defaultMaxOutput = 256 << 10

// Exec is one executed command together with its output. Command and Output are
// already scrubbed.
type Exec struct {
	Command string
	Output  string
	IsError bool
	When    time.Time
	Agent   string
}

// Options scopes a scan.
type Options struct {
	Since      time.Time
	Project    string   // absolute project root; "" scans every project
	ClaudeDirs []string // Claude config dirs (each holds a projects/ subdir)
	CodexDir   string   // Codex home, containing sessions/
	MaxOutput  int      // per-output byte cap; 0 uses defaultMaxOutput
}

// Reader yields executed commands (with output) from one agent's transcripts.
type Reader interface {
	Name() string
	Execs(opts Options) ([]Exec, error)
}

// Claude reads Claude Code JSONL transcripts.
type Claude struct{}

// Name reports the agent this reader covers.
func (Claude) Name() string { return "claude" }

// Execs walks the configured Claude transcript dirs and returns executed Bash
// commands paired with their (scrubbed) output, in issue order. Best-effort: an
// unreadable file or dir is skipped, not fatal.
func (Claude) Execs(opts Options) ([]Exec, error) {
	opts.CodexDir = ""
	return collect(opts), nil
}

func collect(opts Options) []Exec {
	var out []Exec
	WalkSessions(opts, func(session []Exec) { out = append(out, session...) })
	return out
}

// WalkSessions visits one transcript at a time. Consumers such as learn
// must never pair commands across different sessions or different agents.
func WalkSessions(opts Options, visit func([]Exec)) {
	if opts.MaxOutput <= 0 {
		opts.MaxOutput = defaultMaxOutput
	}
	walk := func(root, prefix string, parse func(string, Options) []Exec) {
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() || !strings.HasPrefix(d.Name(), prefix) || !strings.HasSuffix(d.Name(), ".jsonl") {
				return nil
			}
			visit(parse(path, opts))
			return nil
		})
	}
	for _, base := range opts.ClaudeDirs {
		if base == "" {
			continue
		}
		root := filepath.Join(base, "projects")
		if opts.Project != "" {
			root = filepath.Join(root, EncodeClaudeProjectSlug(opts.Project))
		}
		walk(root, "", parseClaudeSession)
	}
	if opts.CodexDir != "" {
		walk(filepath.Join(opts.CodexDir, "sessions"), "rollout-", parseCodexSession)
	}
}

// Skip oversized records without abandoning the remaining session. A large
// image or tool result must not force an unbounded allocation.
func readRecords(path string, visit func([]byte)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	const maxRecord = 8 << 20
	var line []byte
	skip := false
	for {
		part, err := r.ReadSlice('\n')
		if len(line)+len(part) > maxRecord {
			skip = true
		}
		if err == bufio.ErrBufferFull {
			if !skip {
				line = append(line, part...)
			}
			continue
		}
		if !skip {
			if len(line) > 0 {
				part = append(line, part...)
			}
			if len(part) > 0 {
				visit(part)
			}
		}
		line, skip = nil, false
		if err != nil {
			return
		}
	}
}

type claudeRecord struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Message   struct {
		Content []claudeContent `json:"content"`
	} `json:"message"`
}

type claudeContent struct {
	Type      string `json:"type"`
	Name      string `json:"name"`
	ID        string `json:"id"`          // tool_use id
	ToolUseID string `json:"tool_use_id"` // tool_result back-reference
	IsError   bool   `json:"is_error"`    // tool_result
	Input     struct {
		Command string `json:"command"`
	} `json:"input"` // tool_use
	Content json.RawMessage `json:"content"` // tool_result body (string or array)
}

// parseClaudeSession reads one transcript file in order, pairing each Bash
// tool_use with its later tool_result by tool_use_id. Command and output are
// scrubbed; output is capped at max bytes.
func parseClaudeSession(path string, opts Options) []Exec {
	var execs []Exec
	pending := map[string]int{}
	readRecords(path, func(line []byte) {
		if !bytes.Contains(line, []byte("tool_")) {
			return
		}
		var rec claudeRecord
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		ts := parseTS(rec.Timestamp)
		for _, c := range rec.Message.Content {
			switch {
			case c.Type == "tool_use" && c.Name == "Bash" && c.ID != "" && strings.TrimSpace(c.Input.Command) != "":
				if !opts.Since.IsZero() && ts.Before(opts.Since) {
					continue
				}
				pending[c.ID] = len(execs)
				execs = append(execs, Exec{Command: scrub.Scrub(strings.TrimSpace(c.Input.Command)), When: ts, Agent: "claude"})
			case c.Type == "tool_result" && c.ToolUseID != "":
				if idx, ok := pending[c.ToolUseID]; ok {
					execs[idx].IsError = c.IsError
					execs[idx].Output = clip(scrub.Scrub(decodeContent(c.Content)), opts.MaxOutput)
					delete(pending, c.ToolUseID)
				}
			}
		}
	})
	for _, i := range pending {
		execs[i].Command = ""
	}
	return completed(execs)
}

// An incomplete call has no exit status and cannot establish a successful fix.
func completed(execs []Exec) []Exec {
	out := execs[:0]
	for _, e := range execs {
		if e.Command != "" {
			out = append(out, e)
		}
	}
	return out
}

// decodeContent flattens a tool_result content field, which Claude encodes
// either as a plain string or as an array of {type:"text", text:"..."} blocks.
// It returns the full text; the caller scrubs and then caps it (capping here
// would risk slicing a secret before scrub can match it).
func decodeContent(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) == nil {
		var b strings.Builder
		for _, bl := range blocks {
			if bl.Text != "" {
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(bl.Text)
			}
		}
		return b.String()
	}
	return ""
}

// EncodeClaudeProjectSlug reproduces Claude Code's project-directory slug: every
// '/', '.', '_', '\\', ' ', '[', ']' and any non-ASCII rune becomes '-'. So
// /Users/x/ctx-wire becomes -Users-x-ctx-wire. This is the canonical copy of the
// convention; discover and learn delegate here.
func EncodeClaudeProjectSlug(path string) string {
	var b strings.Builder
	b.Grow(len(path))
	for _, r := range path {
		switch {
		case r > 127:
			b.WriteByte('-')
		case r == '/' || r == '.' || r == '_' || r == '\\' || r == ' ' || r == '[' || r == ']':
			b.WriteByte('-')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func clip(s string, max int) string {
	if max > 0 && len(s) > max {
		// Release the potentially large underlying transcript record and
		// avoid splitting a multi-byte code point at the byte cap.
		for max > 0 && !utf8.RuneStart(s[max]) {
			max--
		}
		return strings.Clone(s[:max])
	}
	return s
}

func parseTS(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	return time.Time{}
}
