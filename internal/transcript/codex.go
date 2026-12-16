package transcript

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"

	"ctx-wire/internal/scrub"
)

// Codex reads local rollout JSONL transcripts.
type Codex struct{}

func (Codex) Name() string { return "codex" }
func (Codex) Execs(opts Options) ([]Exec, error) {
	opts.ClaudeDirs = nil
	return collect(opts), nil
}

// IsCodexShell restricts output pairing to actual shell tools.
func IsCodexShell(name string) bool {
	return name == "exec_command" || name == "shell" || name == "shell_command"
}

// CodexCommand extracts the command and workdir from a Codex exec function-call
// arguments JSON. It handles the "cmd" string form ({"cmd":"git status",
// "workdir":"/p"}) and the "command" argv form
// ({"command":["bash","-lc","git status"]}).
func CodexCommand(args string) (cmd, workdir string) {
	if args == "" {
		return "", ""
	}
	var m struct {
		Cmd     string          `json:"cmd"`
		Workdir string          `json:"workdir"`
		Cwd     string          `json:"cwd"`
		Command json.RawMessage `json:"command"`
	}
	if err := json.Unmarshal([]byte(args), &m); err != nil {
		return "", ""
	}
	workdir = m.Workdir
	if workdir == "" {
		workdir = m.Cwd
	}
	if strings.TrimSpace(m.Cmd) != "" {
		return m.Cmd, workdir
	}
	if len(m.Command) > 0 {
		var argv []string
		if json.Unmarshal(m.Command, &argv) == nil {
			return joinShellArgv(argv), workdir
		}
		var s string
		if json.Unmarshal(m.Command, &s) == nil {
			return s, workdir
		}
	}
	return "", workdir
}

// joinShellArgv collapses a shell argv like ["bash","-lc","git status"] to the
// inner script, or joins a plain argv with spaces.
func joinShellArgv(argv []string) string {
	if len(argv) >= 3 {
		if base := filepath.Base(argv[0]); base == "bash" || base == "sh" || base == "zsh" {
			if argv[1] == "-lc" || argv[1] == "-c" || argv[1] == "-lic" {
				return argv[2]
			}
		}
	}
	return strings.Join(argv, " ")
}

type codexRecord struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   struct {
		Type       string          `json:"type"`
		Name       string          `json:"name"`
		CWD        string          `json:"cwd"`
		ID         string          `json:"call_id"`
		Arguments  string          `json:"arguments"`
		Output     json.RawMessage `json:"output"`
		Command    []string        `json:"command"`
		Aggregated string          `json:"aggregated_output"`
		Exit       *int            `json:"exit_code"`
	} `json:"payload"`
}

// A rollout can use a logical directory such as /var/... while Getwd
// returns its physical /private/var/... path. Resolve each distinct working
// directory once per file. Historical directories may no longer exist.
func projectScope(project string) func(string, string) bool {
	cache := map[string]bool{}
	if project != "" {
		if real, err := filepath.EvalSymlinks(project); err == nil {
			project = real
		}
	}
	return func(cwd, workdir string) bool {
		if project == "" {
			return true
		}
		if !filepath.IsAbs(workdir) {
			workdir = filepath.Join(cwd, workdir)
		}
		if !filepath.IsAbs(workdir) {
			return false
		}
		if ok, found := cache[workdir]; found {
			return ok
		}
		dir := workdir
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dir = real
		}
		rel, err := filepath.Rel(project, dir)
		ok := err == nil && filepath.IsLocal(rel)
		cache[workdir] = ok
		return ok
	}
}

func parseCodexSession(path string, opts Options) []Exec {
	inProject := projectScope(opts.Project)
	var cwd string
	var execs []Exec
	calls := map[string]int{}
	readRecords(path, func(line []byte) {
		if !bytes.Contains(line, []byte("function_call")) && !bytes.Contains(line, []byte("exec_command_end")) &&
			!bytes.Contains(line, []byte("session_meta")) && !bytes.Contains(line, []byte("turn_context")) {
			return
		}
		var rec codexRecord
		if json.Unmarshal(line, &rec) != nil {
			return
		}
		p := rec.Payload
		if rec.Type == "session_meta" || rec.Type == "turn_context" {
			if p.CWD != "" {
				cwd = p.CWD
			}
			return
		}
		if p.ID == "" {
			return
		}
		idx, known := calls[p.ID]
		// A rollout can hold both an exec_command_end event and the
		// corresponding function_call_output. Count the call only once.
		if known && idx < 0 {
			return
		}
		event := rec.Type == "event_msg" && p.Type == "exec_command_end" && p.Exit != nil
		if !known {
			var cmd, dir string
			switch {
			case rec.Type == "response_item" && p.Type == "function_call" && IsCodexShell(p.Name):
				cmd, dir = CodexCommand(p.Arguments)
			case event:
				cmd, dir = joinShellArgv(p.Command), p.CWD
			default:
				return
			}
			ts := parseTS(rec.Timestamp)
			if strings.TrimSpace(cmd) == "" || !inProject(cwd, dir) || (!opts.Since.IsZero() && ts.Before(opts.Since)) {
				calls[p.ID] = -1
				return
			}
			idx = len(execs)
			calls[p.ID] = idx
			execs = append(execs, Exec{Command: scrub.Scrub(strings.TrimSpace(cmd)), When: ts, Agent: "codex"})
		}
		var body string
		var exit int
		switch {
		case event:
			body, exit = p.Aggregated, *p.Exit
		case rec.Type == "response_item" && p.Type == "function_call_output":
			var ok bool
			body, exit, ok = codexResult(p.Output)
			if !ok {
				return
			}
		default:
			return
		}
		execs[idx].IsError = exit != 0
		execs[idx].Output = clip(scrub.Scrub(body), opts.MaxOutput)
		calls[p.ID] = -1
	})
	for _, i := range calls {
		if i >= 0 {
			execs[i].Command = ""
		}
	}
	return completed(execs)
}

// Only accept completed calls with an explicit exit status. Never interpret
// exit-like text inside a program's own output as a tool status.
func codexResult(raw json.RawMessage) (string, int, bool) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if !strings.HasPrefix(strings.TrimSpace(s), "{") {
			header, body, ok := strings.Cut(s, "Output:\n")
			if !ok {
				header, body, ok = strings.Cut(s, "Output:\r\n")
			}
			if !ok || len(header) > 4096 || !strings.HasSuffix(header, "\n") {
				return "", 0, false
			}
			for l := range strings.SplitSeq(header, "\n") {
				l = strings.TrimSpace(l)
				if v, ok := strings.CutPrefix(l, "Process exited with code "); ok {
					n, err := strconv.Atoi(v)
					return body, n, err == nil
				}
				if v, ok := strings.CutPrefix(l, "Exit code: "); ok {
					n, err := strconv.Atoi(v)
					return body, n, err == nil
				}
			}
			return "", 0, false
		}
		raw = json.RawMessage(s)
	}
	var obj struct {
		Output   string `json:"output"`
		Metadata struct {
			Exit *int `json:"exit_code"`
		} `json:"metadata"`
	}
	if json.Unmarshal(raw, &obj) != nil || obj.Metadata.Exit == nil {
		return "", 0, false
	}
	return obj.Output, *obj.Metadata.Exit, true
}
