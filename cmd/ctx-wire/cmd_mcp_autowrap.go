package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"ctx-wire/internal/install"
)

// Auto-wrap: `ctx-wire init claude` puts the mcp-wrap --compress relay in front
// of known snapshot-heavy stdio MCP servers, so browser-snapshot compression is
// zero-config. Scoping is deliberate and measure-first: only servers whose
// snapshot output the reducers are built and tested for are wrapped, never
// every stdio server. The change is printed (never silent), `--no-mcp` skips
// it, and `ctx-wire uninstall` reverts every wrap.

func isSnapshotHeavyStdioServer(sc map[string]any, exe string) bool {
	cmd, _ := sc["command"].(string)
	if cmd == "" || sc["url"] != nil || sc["disabled"] == true || sc["enabled"] == false {
		return false
	}
	if typ, ok := sc["type"]; ok && typ != "" && typ != "stdio" {
		return false
	}
	args, ok := sc["args"].([]any)
	if _, present := sc["args"]; present && !ok {
		return false
	}
	if isWrapped(sc, exe) {
		// Only upgrade our own measurement relay. Never chain another relay.
		if args[1] != "--" {
			return false
		}
		cmd, _ = args[2].(string)
		args = args[3:]
	}
	return install.SnapshotLaunch(cmd, args)
}

// mcpWrapApply loads configPath, offers every mcpServers entry (top level and
// per project) to edit, and when edit reports a change splices ONLY those
// entries back into the original bytes (key order and unrelated data
// preserved), backing up the pristine config once and writing atomically.
// It returns the names of the entries that changed.
func mcpWrapApply(configPath string, edit func(name string, sc map[string]any) bool) ([]string, error) {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return nil, err
	}
	var cfg map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", configPath, err)
	}

	type patch struct {
		path  []string
		value map[string]any
	}
	var patches []patch
	var changed []string
	visit := func(servers map[string]any, prefix []string) {
		// Deterministic order so output and tests are stable.
		names := make([]string, 0, len(servers))
		for n := range servers {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			sc, ok := servers[n].(map[string]any)
			if !ok {
				continue // unrecognized shape: never touched
			}
			if edit(n, sc) {
				path := append(append([]string{}, prefix...), n)
				patches = append(patches, patch{path: path, value: sc})
				changed = append(changed, n)
			}
		}
	}
	if servers, ok := cfg["mcpServers"].(map[string]any); ok {
		visit(servers, []string{"mcpServers"})
	}
	if projects, ok := cfg["projects"].(map[string]any); ok {
		pks := make([]string, 0, len(projects))
		for pk := range projects {
			pks = append(pks, pk)
		}
		sort.Strings(pks)
		for _, pk := range pks {
			if pm, ok := projects[pk].(map[string]any); ok {
				if servers, ok := pm["mcpServers"].(map[string]any); ok {
					visit(servers, []string{"projects", pk, "mcpServers"})
				}
			}
		}
	}
	if len(patches) == 0 {
		return nil, nil
	}

	out := raw
	for _, p := range patches {
		next, perr := patchJSONValue(out, p.path, p.value)
		if perr != nil {
			return nil, fmt.Errorf("cannot rewrite %s: %w", strings.Join(p.path, "."), perr)
		}
		out = next
	}
	if json.Unmarshal(out, new(map[string]any)) != nil {
		return nil, fmt.Errorf("refusing to write malformed config")
	}
	// Back up the pristine config once; never clobber an earlier backup (it may
	// hold the user's true original from before the first wrap).
	if err := install.WriteMCPConfig(configPath, raw, out); err != nil {
		return nil, err
	}
	return changed, nil
}

func dedupeStrings(in []string) []string {
	seen := map[string]bool{}
	out := in[:0]
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// autoWrapSnapshotMCP wraps every known snapshot-heavy stdio server in the
// config with `mcp-wrap --compress` (upgrading measurement-only wraps in
// place). A missing config is not an error: there is simply nothing to wrap.
func autoWrapSnapshotMCP(configPath, exe string) ([]string, error) {
	if configPath == "" {
		configPath = defaultMCPConfigPath()
	}
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		return nil, nil
	}
	names, err := mcpWrapApply(configPath, func(name string, sc map[string]any) bool {
		if !isSnapshotHeavyStdioServer(sc, exe) || !wrapServerEntry(sc, exe, true) {
			return false
		}
		args := sc["args"].([]any)
		sc["args"] = append([]any{"mcp-wrap", "--compress", "--agent=claude"}, args[2:]...)
		return true
	})
	return dedupeStrings(names), err
}

// Scoped uninstall removes just the auto-installed relays. A full uninstall
// also restores manual relays which would stop working without the binary.
func unwrapClaudeMCP(configPath string, full bool) ([]string, error) {
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		return nil, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	installed, _ := install.SelfInstallPath()
	return mcpWrapApply(configPath, func(name string, sc map[string]any) bool {
		if !full && !claudeAutoRelay(toStringList(sc["args"])) {
			return false
		}
		return unwrapServerEntry(sc, exe) || (installed != "" && unwrapServerEntry(sc, installed))
	})
}

func unwrapClaudeProfiles(full bool) ([]string, error) {
	dirs, err := install.ClaudeConfigDirs()
	if err != nil {
		return nil, err
	}
	var names []string
	for _, dir := range dirs {
		servers, err := unwrapClaudeMCP(install.ClaudeMCPConfigPath(dir), full)
		if err != nil {
			return nil, err
		}
		names = append(names, servers...)
	}
	return dedupeStrings(names), nil
}
