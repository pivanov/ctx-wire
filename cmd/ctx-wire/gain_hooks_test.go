package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ctx-wire/internal/gain"
	"ctx-wire/internal/install"
)

func TestIntegrationHealthDistinguishesWiringAndEvidence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CTX_WIRE_GAIN", "1")
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	s := &gain.Summary{}
	if got := integrationHealth(s, ""); len(got) != 0 {
		t.Fatal(got)
	}
	codex, _ := install.CodexHooksPath()
	if _, err := install.InstallCodexHooks(codex); err != nil {
		t.Fatal(err)
	}
	claude, _ := install.ClaudeSettingsPath()
	if _, err := install.InstallClaude(claude); err != nil {
		t.Fatal(err)
	}
	h := integrationHealth(s, "")
	if len(h) != 2 || h[0].Configuration != "configured" || h[1].Configuration != "shell only" || !strings.Contains(h[0].Traffic, "no hook activity") {
		t.Fatal(h)
	}
	cfg, _ := install.CodexConfigPath()
	if err := os.WriteFile(cfg, []byte("[features]\nhooks=false\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := integrationHealth(s, "codex"); len(got) != 1 || got[0].Configuration != "disabled" {
		t.Fatal(got)
	}
	if err := os.WriteFile(cfg, []byte("[features]\nhooks=true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s.ByAgent = []gain.AgentStat{{Agent: "codex", Activity: gain.Activity{LastHook: "2026-01-02T03:04:05Z"}}}
	h = integrationHealth(s, "codex")
	if len(h) != 1 || h[0].Configuration != "configured" || !strings.Contains(h[0].Traffic, "last hook record") {
		t.Fatal(h)
	}
	if _, err := install.InstallClaudeReadCeiling(claude); err != nil {
		t.Fatal(err)
	}
	if h := integrationHealth(s, "claude"); len(h) != 1 || h[0].Configuration != "configured" {
		t.Fatal(h)
	}
}
