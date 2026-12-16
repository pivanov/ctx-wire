package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"ctx-wire/internal/install"
)

// defaultMCPConfigPath is the Claude Code config that holds mcpServers entries.
func defaultMCPConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude.json")
}

// mcpWrapInstall rewrites every mcpServers entry named `name` (top-level and per
// project) so the server is launched through `ctx-wire mcp-wrap --`, which
// measures its tools/call token cost. Idempotent (an already-wrapped entry is
// left alone) and reversible (mcpWrapUninstall restores it). The config is
// backed up and written atomically; all other data is preserved.
func mcpWrapInstall(configPath, name string, compress bool) int {
	return mcpWrapEdit(configPath, name, true, compress)
}

func mcpWrapUninstall(configPath, name string) int {
	return mcpWrapEdit(configPath, name, false, false)
}

func mcpWrapEdit(configPath, name string, enable, compress bool) int {
	if configPath == "" {
		configPath = defaultMCPConfigPath()
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "ctx-wire mcp-wrap: %v\n", err)
		return 1
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}

	installed, _ := install.SelfInstallPath()
	changed, err := mcpWrapApply(configPath, func(current string, sc map[string]any) bool {
		if current != name {
			return false
		}
		relay := exe
		if installed != "" && isWrapped(sc, installed) {
			relay = installed
		}
		if enable {
			return wrapServerEntry(sc, relay, compress)
		}
		return unwrapServerEntry(sc, relay)
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "ctx-wire mcp-wrap: %v\n", err)
		return 1
	}
	theme := themeForStdout()
	if len(changed) == 0 {
		verb := "wrap"
		if !enable {
			verb = "unwrap"
		}
		fmt.Printf("%s no %q mcpServers entry to %s in %s (already in the target state, or not found)\n",
			theme.Dim.Render("mcp-wrap:"), name, verb, configPath)
		return 0
	}

	bak := configPath + ".ctxw-bak"
	action := "wrapped"
	if !enable {
		action = "unwrapped"
	}
	fmt.Printf("%s %s %d %q entr%s in %s (backup: %s)\n",
		theme.Success(), action, len(changed), name, plural(len(changed)), theme.Path.Render(configPath), bak)
	fmt.Printf("%s restart the agent so it picks up the change\n", theme.Dim.Render("then:"))
	return 0
}

// wrapServerEntry rewrites a stdio server entry to launch through ctx-wire
// mcp-wrap. It returns false when there is nothing to do (already wrapped, or no
// command). The original command and args are recoverable from the wrapped form,
// so unwrap needs no separate record.
func wrapServerEntry(sc map[string]any, exe string, compress bool) bool {
	cmd, ok := sc["command"].(string)
	if !ok || cmd == "" {
		return false
	}
	if isWrapped(sc, exe) {
		// Already wrapped. Upgrade a measurement-only wrap (`mcp-wrap --`) to
		// compression when --compress is requested; otherwise no-op (idempotent).
		// Never downgrade. Without this, `install --compress` on a server already
		// wrapped for Phase-0 measurement would silently leave compression off.
		args := toStringList(sc["args"])
		alreadyCompress := len(args) >= 2 && args[1] == "--compress"
		if compress && !alreadyCompress {
			newArgs := []any{"mcp-wrap", "--compress"}
			for _, a := range args[1:] { // keep "--", origCmd, origArgs...
				newArgs = append(newArgs, a)
			}
			sc["args"] = newArgs
			return true
		}
		return false
	}
	origArgs := toStringList(sc["args"])
	newArgs := []any{"mcp-wrap"}
	if compress {
		newArgs = append(newArgs, "--compress")
	}
	newArgs = append(newArgs, "--", cmd)
	for _, a := range origArgs {
		newArgs = append(newArgs, a)
	}
	sc["command"] = exe
	sc["args"] = newArgs
	return true
}

func unwrapServerEntry(sc map[string]any, exe string) bool {
	if !isWrapped(sc, exe) {
		return false
	}
	args := toStringList(sc["args"]) // ["mcp-wrap"(,"--compress"),"--",origCmd,origArgs...]
	sep := -1
	for i, a := range args {
		if a == "--" {
			sep = i
			break
		}
	}
	if sep < 0 || sep+1 >= len(args) {
		return false
	}
	sc["command"] = args[sep+1]
	rest := []any{}
	for _, a := range args[sep+2:] {
		rest = append(rest, a)
	}
	sc["args"] = rest
	return true
}

// isWrapped reports whether sc is an entry THIS tool wrapped: it launches the
// current ctx-wire executable AND carries the `mcp-wrap [--compress] --` arg
// shape. Requiring the command to match (not just the args) means uninstall never
// rewrites a user's own server that happens to pass `mcp-wrap --` to some other
// program. Both the measurement (`mcp-wrap --`) and compression
// (`mcp-wrap --compress --`) shapes are recognized, so an upgrade unwraps cleanly.
func isWrapped(sc map[string]any, exe string) bool {
	cmd, _ := sc["command"].(string)
	args := toStringList(sc["args"])
	if cmd != exe || len(args) < 3 || args[0] != "mcp-wrap" {
		return false
	}
	return args[1] == "--" || (args[1] == "--compress" && len(args) >= 4 && args[2] == "--") || claudeAutoRelay(args)
}

func claudeAutoRelay(args []string) bool {
	return len(args) >= 5 && args[0] == "mcp-wrap" && args[1] == "--compress" && args[2] == "--agent=claude" && args[3] == "--"
}

func toStringList(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, e := range arr {
		s, ok := e.(string)
		if !ok {
			return nil
		}
		out = append(out, s)
	}
	return out
}

func plural(n int) string {
	if n == 1 {
		return "y"
	}
	return "ies"
}

// patchJSONValue replaces the JSON value at the given object path inside raw with
// the encoding of value, splicing it into the original bytes so the rest of the
// document is byte-for-byte unchanged. The replacement is indented to match the
// line the value sits on, keeping the diff local to the touched entry.
func patchJSONValue(raw []byte, path []string, value any) ([]byte, error) {
	start, end, err := jsonValueSpan(raw, path)
	if err != nil {
		return nil, err
	}
	lineStart := bytes.LastIndexByte(raw[:start], '\n') + 1 // 0 when on the first line
	indent := leadingWhitespace(raw[lineStart:start])
	enc, err := json.MarshalIndent(value, indent, "  ")
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(raw)-(end-start)+len(enc))
	out = append(out, raw[:start]...)
	out = append(out, enc...)
	out = append(out, raw[end:]...)
	return out, nil
}

func leadingWhitespace(b []byte) string {
	n := 0
	for n < len(b) && (b[n] == ' ' || b[n] == '\t') {
		n++
	}
	return string(b[:n])
}

// jsonValueSpan returns the [start,end) byte range of the JSON value at the given
// object path within raw, located by streaming the document so nothing else is
// disturbed.
func jsonValueSpan(raw []byte, path []string) (int, int, error) {
	if len(path) == 0 {
		return 0, 0, fmt.Errorf("empty path")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	start, end, err := spanFromDecoder(dec, path)
	return int(start), int(end), err
}

func spanFromDecoder(dec *json.Decoder, path []string) (int64, int64, error) {
	t, err := dec.Token()
	if err != nil {
		return 0, 0, err
	}
	if d, ok := t.(json.Delim); !ok || d != '{' {
		return 0, 0, fmt.Errorf("expected an object while resolving %q", path[0])
	}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return 0, 0, err
		}
		key, _ := kt.(string)
		if key == path[0] {
			if len(path) == 1 {
				var rm json.RawMessage
				if err := dec.Decode(&rm); err != nil {
					return 0, 0, err
				}
				end := dec.InputOffset()
				return end - int64(len(rm)), end, nil
			}
			return spanFromDecoder(dec, path[1:])
		}
		// Skip this value (object, array, or scalar) and keep scanning.
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return 0, 0, err
		}
	}
	return 0, 0, fmt.Errorf("key %q not found", path[0])
}
