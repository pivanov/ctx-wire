package install

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpgradeManagedHooksPreservesUserSettings(t *testing.T) {
	for _, name := range []string{"claude", "codex"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			f := hookFiles{name, filepath.Join(dir, "settings.json"), filepath.Join(dir, "instructions.md")}
			legacy := `{"keep": 9007199254740993, "hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"ctx-wire hook ` + name + `"}]},{"matcher":"Bash","hooks":[{"type":"command","command":"my-own-hook"}]}]}}`
			if err := os.WriteFile(f.settings, []byte(legacy), 0600); err != nil {
				t.Fatal(err)
			}
			doc := "keep before\n\n" + legacyRulesBlock + "\nkeep after\n"
			if err := os.WriteFile(f.instructions, []byte(doc), 0600); err != nil {
				t.Fatal(err)
			}
			pinWindowsHookCommand(t)
			if err := f.refresh(); err != nil {
				t.Fatal(err)
			}
			settings, err := os.ReadFile(f.settings)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := inspectHooks(settings, name)
			if !got.Shell || got.Secondary || got.Outdated || !strings.Contains(string(settings), `"keep": 9007199254740993`) || !strings.Contains(string(settings), "my-own-hook") || !strings.Contains(string(settings), "ctx-wire.exe") {
				t.Fatalf("bad migration: %s", settings)
			}
			wantDoc := strings.Replace(doc, legacyRulesBlock, ctxWireRulesBlock, 1)
			updated, _ := os.ReadFile(f.instructions)
			if string(updated) != wantDoc || !strings.Contains(string(updated), "--symbol") {
				t.Fatalf("instructions: %s", updated)
			}
			if err := f.refresh(); err != nil {
				t.Fatal(err)
			}
			again, _ := os.ReadFile(f.settings)
			if string(again) != string(settings) {
				t.Fatal("not idempotent")
			}
		})
	}
}

func TestHookUpgradeNeverReinstallsOrOverridesEdits(t *testing.T) {
	dir := t.TempDir()
	f := hookFiles{"codex", filepath.Join(dir, "hooks.json"), filepath.Join(dir, "AGENTS.md")}
	pinWindowsHookCommand(t)
	if err := f.refresh(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.settings); !os.IsNotExist(err) {
		t.Fatal("created missing config")
	}
	edited := strings.Replace(legacyRulesBlock, "Always", "Sometimes", 1)
	if err := os.WriteFile(f.instructions, []byte(edited), 0600); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{
		`{}`,
		`{invalid`,
		`{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"ctx-wire hook codex","timeout":8}]}]}}`,
		`{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"/custom/ctx-wire hook codex"}]}]}}`,
		`{"disableAllHooks":true,"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"ctx-wire hook codex"}]}]}}`,
		`{"hooks":{"PreToolUse":[{"matcher":"Other","hooks":[{"type":"command","command":"ctx-wire hook codex"}]}]}}`,
	} {
		if err := os.WriteFile(f.settings, []byte(entry), 0600); err != nil {
			t.Fatal(err)
		}
		if err := f.refresh(); err != nil {
			t.Fatal(err)
		}
		got, _ := os.ReadFile(f.settings)
		if string(got) != entry {
			t.Fatalf("rewrote %q", entry)
		}
		got, _ = os.ReadFile(f.instructions)
		if string(got) != edited {
			t.Fatal("rewrote custom guidance")
		}
	}
}

func TestHookSyncRespectsFeatureAndBackup(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("CODEX_HOME", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, ".claude"))
	settings := filepath.Join(dir, "hooks.json")
	doc := filepath.Join(dir, "AGENTS.md")
	cfg := filepath.Join(dir, "config.toml")
	crlf := strings.ReplaceAll(legacyRulesBlock, "\n", "\r\n")
	for path, body := range map[string]string{
		cfg: "[features]\nhooks=false\n", settings: `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"ctx-wire hook codex"}]}]}}`, doc: crlf, doc + ".bak": "my original",
	} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CTX_WIRE_HOOK_SYNC", "1")
	if !refreshAgentHooks() {
		t.Fatal("disabled hooks caused a retry")
	}
	data, _ := os.ReadFile(doc)
	if string(data) != crlf {
		t.Fatal("modified disabled config")
	}
	if err := os.WriteFile(cfg, []byte("[features]\nhooks=true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CTX_WIRE_HOOK_SYNC", "0")
	if !refreshAgentHooks() {
		t.Fatal("opt-out caused a retry")
	}
	data, _ = os.ReadFile(doc)
	if string(data) != crlf {
		t.Fatal("ignored opt-out")
	}
	t.Setenv("CTX_WIRE_HOOK_SYNC", "1")
	if !refreshAgentHooks() {
		t.Fatal("refresh failed")
	}
	data, _ = os.ReadFile(doc)
	if string(data) != strings.ReplaceAll(ctxWireRulesBlock, "\n", "\r\n") {
		t.Fatal("CRLF migration failed")
	}
	data, _ = os.ReadFile(doc + ".bak")
	if string(data) != "my original" {
		t.Fatal("overwrote a backup")
	}
	if err := replaceIfUnchanged(doc, []byte(crlf), []byte("overwrite")); err == nil {
		t.Fatal("accepted a stale document")
	}
}
