package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// HookState describes configured entries, never whether a host trusted or
// executed them. Gain combines this with observed hook traffic.
type HookState struct {
	Agent                                                  string
	Shell, Secondary, Disabled, Invalid, Managed, Outdated bool
}

type hookFiles struct {
	agent, settings, instructions string
}

func managedHookFiles() []hookFiles {
	var files []hookFiles
	if path, err := CodexHooksPath(); err == nil {
		doc, _ := CodexAgentsPath()
		files = append(files, hookFiles{"codex", path, doc})
	}
	dirs, _ := ClaudeConfigDirs()
	for _, dir := range dirs {
		files = append(files, hookFiles{"claude", filepath.Join(dir, "settings.json"), filepath.Join(dir, "CLAUDE.md")})
	}
	return files
}

func AgentHooks() []HookState {
	var states []HookState
	for _, files := range managedHookFiles() {
		data, err := os.ReadFile(files.settings)
		h, _ := inspectHooks(data, files.agent)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			h.Invalid = true
		}
		if !h.Managed {
			doc, _ := os.ReadFile(files.instructions)
			h.Managed = bytes.Contains(doc, []byte(ctxWireBlockStart))
		}
		files.applyFeatureFlag(&h)
		states = append(states, h)
	}
	return states
}

func (f hookFiles) applyFeatureFlag(h *HookState) {
	if h.Agent != "codex" || !h.Managed {
		return
	}
	enabled, err := CodexHooksEnabled(filepath.Join(filepath.Dir(f.settings), "config.toml"))
	h.Invalid = h.Invalid || err != nil
	h.Disabled = h.Disabled || !enabled
}

// inspectHooks also counts exact legacy entries eligible for migration.
// Only the bare command shipped by older builds can need canonicalization
// (Windows). Leave absolute paths, wrappers, extra keys and matchers alone.
func inspectHooks(data []byte, name string) (HookState, int) {
	h := HookState{Agent: name}
	if len(data) == 0 {
		return h, 0
	}
	var doc struct {
		Hooks    map[string][]map[string]any `json:"hooks"`
		Disabled bool                        `json:"disableAllHooks"`
	}
	if json.Unmarshal(data, &doc) != nil {
		h.Invalid = true
		return h, 0
	}
	h.Disabled = doc.Disabled
	events := map[string]string{"PreToolUse": "Bash"}
	if name == "claude" {
		events["PostToolUse"] = "Read"
	} else {
		events["PermissionRequest"] = "Bash"
	}
	legacy := 0
	for event, matcher := range events {
		for _, entry := range doc.Hooks[event] {
			if entry["matcher"] != matcher {
				continue
			}
			commands, _ := entry["hooks"].([]any)
			for _, cmd := range commands {
				c, _ := cmd.(map[string]any)
				s, _ := c["command"].(string)
				if c["type"] != "command" || !isHookCommand(s, name) {
					continue
				}
				h.Managed = true
				if event == "PreToolUse" {
					h.Shell = true
				} else {
					h.Secondary = true
				}
				if len(entry) == 2 && len(commands) == 1 && len(c) == 2 && s == "ctx-wire hook "+name && s != hookCommand(name) {
					legacy++
					h.Outdated = true
				}
			}
		}
	}
	return h, legacy
}

// refreshAgentHooks runs once per version. Never add a missing hook, enable
// a feature, change an approval decision, or re-create a deleted file.
func refreshAgentHooks() bool {
	if os.Getenv("CTX_WIRE_HOOK_SYNC") == "0" {
		return true
	}
	settled := true
	for _, f := range managedHookFiles() {
		if err := f.refresh(); err != nil {
			settled = false
		}
	}
	return settled
}

func (f hookFiles) refresh() error {
	regular := func(path string) ([]byte, error) {
		st, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if !st.Mode().IsRegular() {
			return nil, nil
		}
		return os.ReadFile(path)
	}
	data, err := regular(f.settings)
	if err != nil {
		return err
	}
	h, count := inspectHooks(data, f.agent)
	f.applyFeatureFlag(&h)
	if !h.Managed || h.Invalid || h.Disabled {
		return nil
	}
	if count > 0 {
		// Splice only unambiguous command strings. Preserve unrelated JSON
		// verbatim, including unknown fields, numbers and formatting.
		old, _ := json.Marshal("ctx-wire hook " + f.agent)
		want, _ := json.Marshal(hookCommand(f.agent))
		if bytes.Count(data, old) == count {
			next := bytes.ReplaceAll(data, old, want)
			// An escaped command plus a matching unrelated value must
			// never result in a replacement outside the matching hook.
			if updated, n := inspectHooks(next, f.agent); updated.Invalid || !updated.Managed || n != 0 {
				return nil
			}
			if err := replaceIfUnchanged(f.settings, data, next); err != nil {
				return err
			}
		}
	}
	if !h.Shell {
		return nil
	}
	doc, err := regular(f.instructions)
	if err != nil {
		return err
	}
	s := string(doc)
	if strings.Count(s, ctxWireBlockStart) != 1 || strings.Count(s, ctxWireBlockEnd) != 1 {
		return nil
	}
	old, newBlock := legacyRulesBlock, ctxWireRulesBlock
	if strings.Contains(s, "\r\n") {
		old = strings.ReplaceAll(old, "\n", "\r\n")
		newBlock = strings.ReplaceAll(newBlock, "\n", "\r\n")
	}
	if !strings.Contains(s, old) {
		return nil
	}
	return replaceIfUnchanged(f.instructions, doc, []byte(strings.Replace(s, old, newBlock, 1)))
}

func replaceIfUnchanged(path string, before, after []byte) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("leaving non-regular file %s unchanged", path)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, before) {
		return fmt.Errorf("%s changed during update, retry with the latest settings", path)
	}
	// Avoid overwriting a user's existing .bak during background sync.
	return writeAtomic(path, after, false)
}
