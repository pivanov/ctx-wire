package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	codexRelayPrefix = `"mcp-wrap", "--compress", "--agent=codex", "--", `
	addedArgsSuffix  = `] # ctx-wire:added-args`
)

var (
	mcpTable        = regexp.MustCompile(`^\s*\[mcp_servers\.(?:([\w-]+)|"([\w.-]+)"|'([\w.-]+)')\]\s*(?:#.*)?$`)
	mcpString       = `("(?:[^"\\]|\\.)*"|'[^']*')`
	mcpCommand      = regexp.MustCompile(`^(\s*command\s*=\s*)` + mcpString + `(\s*(?:#.*)?)$`)
	mcpArgs         = regexp.MustCompile(`^\s*args\s*=\s*\[`)
	originalCommand = regexp.MustCompile("^" + mcpString + ", ")
)

// CodexSnapshotRelay prefixes the launch argv in standard stdio server tables.
// No reserialization of the user's config. Keep even comments, line endings and
// the original command's quoting. An independent whole-document decode must
// match exactly the expected changes or the file is left alone.
func CodexSnapshotRelay(path, exe string, enable bool) ([]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !enable && !bytes.Contains(data, []byte("--agent=codex")) {
		return nil, nil
	}
	var expected map[string]any
	if toml.Unmarshal(data, &expected) != nil {
		return nil, fmt.Errorf("cannot safely edit Codex MCP configuration")
	}
	servers, _ := expected["mcp_servers"].(map[string]any)
	if len(servers) == 0 {
		return nil, nil
	}
	lines := strings.Split(string(data), "\n")
	var changed []string
	for i, line := range lines {
		header := mcpTable.FindStringSubmatch(line)
		if header == nil {
			continue
		}
		name := header[1] + header[2] + header[3]
		server, _ := servers[name].(map[string]any)
		if server == nil {
			continue
		}
		if editCodexServer(lines[i+1:codexSectionEnd(lines, i)], server, exe, enable) {
			changed = append(changed, name)
		}
	}
	// A reformatted relay may no longer be safely reversible. Do not let a
	// full uninstall delete the executable while such a reference remains.
	if !enable {
		for _, v := range servers {
			s, _ := v.(map[string]any)
			args, _ := s["args"].([]any)
			cmd, _ := s["command"].(string)
			if managedRelay(cmd, args) {
				return nil, fmt.Errorf("edited Codex MCP relay still present in %s, restore its original launch before uninstalling", path)
			}
		}
	}
	if len(changed) == 0 {
		return nil, nil
	}
	// NUL is forbidden in valid TOML. Use it as a deletion marker so
	// removing a generated args line leaves the original whitespace intact.
	lines = slices.DeleteFunc(lines, func(s string) bool { return s == "\x00" })
	out := []byte(strings.Join(lines, "\n"))
	var check map[string]any
	if toml.Unmarshal(out, &check) != nil || !reflect.DeepEqual(expected, check) {
		return nil, fmt.Errorf("ambiguous Codex MCP edit, configuration left unchanged")
	}
	if err := WriteMCPConfig(path, data, out); err != nil {
		return nil, err
	}
	return changed, nil
}

func managedRelay(cmd string, args []any) bool {
	base := strings.ToLower(filepath.Base(cmd))
	return (base == "ctx-wire" || base == "ctx-wire.exe") && len(args) >= 5 && args[0] == "mcp-wrap" &&
		args[1] == "--compress" && args[2] == "--agent=codex" && args[3] == "--"
}

func editCodexServer(lines []string, server map[string]any, exe string, enable bool) bool {
	cmd, _ := server["command"].(string)
	args, array := server["args"].([]any)
	if cmd == "" || (!array && server["args"] != nil) {
		return false
	}
	for _, arg := range args {
		if _, ok := arg.(string); !ok {
			return false
		}
	}
	if enable {
		if exe == "" || server["url"] != nil || server["enabled"] == false || !SnapshotLaunch(cmd, args) {
			return false
		}
	} else if !managedRelay(cmd, args) {
		return false
	}
	ci, ai := -1, -1
	for i, line := range lines {
		if mcpCommand.MatchString(line) {
			ci = i
		}
		if mcpArgs.MatchString(line) {
			ai = i
		}
	}
	if ci < 0 || (ai < 0 && server["args"] != nil) {
		return false
	}
	c := mcpCommand.FindStringSubmatch(lines[ci])
	if enable {
		q, _ := json.Marshal(exe)
		lead := codexRelayPrefix + c[2] + ", "
		lines[ci] = c[1] + string(q) + c[3]
		if ai < 0 {
			eol := ""
			if strings.HasSuffix(c[3], "\r") {
				eol = "\r"
			}
			lines[ci] += "\nargs = [" + lead + addedArgsSuffix + eol
		} else {
			n := len(mcpArgs.FindString(lines[ai]))
			lines[ai] = lines[ai][:n] + lead + lines[ai][n:]
		}
		server["command"] = exe
		server["args"] = append([]any{"mcp-wrap", "--compress", "--agent=codex", "--", cmd}, args...)
		return true
	}
	start := mcpArgs.FindString(lines[ai])
	rest, ok := strings.CutPrefix(lines[ai][len(start):], codexRelayPrefix)
	if !ok {
		return false
	}
	m := originalCommand.FindStringSubmatch(rest)
	if m == nil {
		return false
	}
	lines[ci] = c[1] + m[1] + c[3]
	rest = rest[len(m[0]):]
	if len(args) == 5 && strings.TrimSuffix(rest, "\r") == addedArgsSuffix && ai == ci+1 {
		// Remove only a generated args line, never an existing empty array.
		lines[ai] = "\x00"
		delete(server, "args")
	} else {
		lines[ai] = start + rest
		server["args"] = args[5:]
	}
	server["command"] = args[4]
	return true
}

// SnapshotLaunch recognizes only direct browser servers and well-known npm
// launchers. Never identify an arbitrary program by a substring of its args.
func SnapshotLaunch(cmd string, args []any) bool {
	for _, a := range args {
		if _, ok := a.(string); !ok {
			return false
		}
	}
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(cmd)), ".cmd")
	if base == "chrome-devtools-mcp" || base == "playwright-mcp" {
		return true
	}
	switch base {
	case "npx", "bunx", "pnpm", "yarn", "npm":
		for _, a := range args {
			s := a.(string)
			switch s {
			case "-y", "--yes", "dlx", "exec", "--":
				continue
			}
			return s == "chrome-devtools-mcp" || strings.HasPrefix(s, "chrome-devtools-mcp@") ||
				s == "@playwright/mcp" || strings.HasPrefix(s, "@playwright/mcp@")
		}
	}
	return false
}
