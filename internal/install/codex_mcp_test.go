package install

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

func TestCodexSnapshotRelayPreservesConfiguration(t *testing.T) {
	for _, eol := range []string{"\n", "\r\n"} {
		const exe = "/Users/Example User/.local/bin/ctx-wire"
		d := t.TempDir()
		path := filepath.Join(d, "config.toml")
		input := strings.ReplaceAll(`model = "test"
[mcp_servers.chrome]
command = 'npx' # launcher
args = [
   "-y", "chrome-devtools-mcp@latest", # keep this
   "--isolated"
]
enabled_tools = ["take_snapshot"]
[mcp_servers.chrome.env]
FLAG = "ok"
[mcp_servers."play.test"]
args=["@playwright/mcp", "--headless"]
command="npx"
[mcp_servers.disabled]
command="npx"
args=["chrome-devtools-mcp"]
enabled=false
[mcp_servers.remote]
url="https://example.test/mcp"
[mcp_servers.other]
command="echo"
args=["chrome-devtools-mcp"]
`, "\n", eol)
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		names, err := CodexSnapshotRelay(path, exe, true)
		if err != nil || !reflect.DeepEqual(names, []string{"chrome", "play.test"}) {
			t.Fatalf("wrap: %v %v", names, err)
		}
		var cfg struct {
			Servers map[string]struct {
				Command string
				Args    []string
			} `toml:"mcp_servers"`
		}
		raw, _ := os.ReadFile(path)
		if err := toml.Unmarshal(raw, &cfg); err != nil {
			t.Fatal(err)
		}
		if got := cfg.Servers["chrome"]; got.Command != exe || !reflect.DeepEqual(got.Args, []string{"mcp-wrap", "--compress", "--agent=codex", "--", "npx", "-y", "chrome-devtools-mcp@latest", "--isolated"}) {
			t.Fatal(got)
		}
		if again, err := CodexSnapshotRelay(path, exe, true); err != nil || len(again) != 0 {
			t.Fatal(again, err)
		}
		if names, err = CodexSnapshotRelay(path, "", false); err != nil || len(names) != 2 {
			t.Fatal(names, err)
		}
		got, _ := os.ReadFile(path)
		if string(got) != input {
			t.Fatalf("round trip changed config: %q", got)
		}
	}
}

func TestCodexSnapshotRelayNoArgs(t *testing.T) {
	for _, args := range []string{"", "args = []\n"} {
		path := filepath.Join(t.TempDir(), "config.toml")
		input := "[mcp_servers.direct]\ncommand = \"chrome-devtools-mcp\"\n" + args
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		for _, enable := range []bool{true, false} {
			names, err := CodexSnapshotRelay(path, "/bin/ctx-wire", enable)
			if err != nil || len(names) != 1 {
				t.Fatalf("mode %v %v: %v", enable, names, err)
			}
		}
		got, _ := os.ReadFile(path)
		if string(got) != input {
			t.Fatalf("round trip changed config: %q", got)
		}
	}
}

func TestCodexSnapshotRelayLeavesAmbiguousEditsIntact(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	const input = "[mcp_servers.chrome]\ncommand = \"npx\"\nargs=[\"chrome-devtools-mcp\"]\n"
	if err := os.WriteFile(path, []byte(input), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := CodexSnapshotRelay(path, "/bin/ctx-wire", true); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	edited := strings.Replace(string(data), codexRelayPrefix, strings.ReplaceAll(codexRelayPrefix, ", ", ",\n "), 1)
	if err := os.WriteFile(path, []byte(edited), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := CodexSnapshotRelay(path, "", false); err == nil {
		t.Fatal("would orphan a customized relay")
	}
	after, _ := os.ReadFile(path)
	if string(after) != edited {
		t.Fatal("modified custom layout")
	}
	backup, _ := os.ReadFile(path + ".ctxw-bak")
	if string(backup) != input {
		t.Fatal("original backup missing")
	}
}
