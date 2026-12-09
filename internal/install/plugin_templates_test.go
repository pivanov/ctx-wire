package install

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func sha(s string) string { return templateHash(s) }

// TestPluginTemplatesListTheirOwnHash fails as soon as a template changes, so
// the new version joins the shipped list. Without it, the next update would
// treat users' copies of that version as hand-edited and never refresh them.
func TestPluginTemplatesListTheirOwnHash(t *testing.T) {
	for name, tmpl := range map[string]pluginTemplate{
		"opencode_plugin.ts": opencodeTemplate,
		"pi_plugin.ts":       piTemplate,
		"hermes_plugin.py":   hermesInitTemplate,
		"hermes_plugin.yaml": hermesManifestTemplate,
	} {
		seen := map[string]bool{}
		for _, h := range tmpl.shipped {
			if len(h) != 64 || seen[h] {
				t.Errorf("%s: malformed or duplicate shipped hash %q", name, h)
			}
			seen[h] = true
		}
		if h := sha(tmpl.content); !seen[h] {
			t.Errorf("%s changed: append %q to its shipped list in plugin_templates.go (keep the old hashes)", name, h)
		}
	}
}

// fakeTemplate is a template with one older shipped version, "old".
var fakeTemplate = pluginTemplate{content: "new\n", shipped: []string{sha("old\n"), sha("new\n")}}

func TestPluginTemplateState(t *testing.T) {
	for content, want := range map[string]PluginState{
		"new\n":   PluginCurrent,
		"new\r\n": PluginCurrent,
		"old\n":   PluginOutdated,
		"old\r\n": PluginOutdated,
		"mine\n":  PluginEdited,
		"":        PluginEdited,
	} {
		if got := fakeTemplate.state([]byte(content)); got != want {
			t.Errorf("state(%q) = %v, want %v", content, got, want)
		}
	}
	// A Windows checkout with core.autocrlf embeds CRLF templates.
	crlf := pluginTemplate{content: "new\r\n", shipped: fakeTemplate.shipped}
	if got := crlf.state([]byte("new\n")); got != PluginCurrent {
		t.Errorf("CRLF template vs LF file: %v, want PluginCurrent", got)
	}
	if got := fakeTemplate.stateOf(filepath.Join(t.TempDir(), "nope")); got != PluginMissing {
		t.Errorf("missing file: state %v, want PluginMissing", got)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// TestPluginTemplateInstall: init backs up only a file the user edited.
func TestPluginTemplateInstall(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name, before string
		changed, bak bool
	}{
		{"missing", "", true, false},
		{"outdated", "old\n", true, false},
		{"edited", "mine\n", true, true},
		{"current", "new\n", false, false},
	} {
		path := filepath.Join(dir, tc.name, "plugin.ts")
		if tc.before != "" {
			writeFile(t, path, tc.before)
		}
		changed, err := fakeTemplate.install(path)
		if err != nil || changed != tc.changed {
			t.Errorf("%s: install = (%v, %v), want (%v, nil)", tc.name, changed, err, tc.changed)
		}
		if got := readFile(t, path); got != "new\n" {
			t.Errorf("%s: content %q, want the current template", tc.name, got)
		}
		if exists(path+".bak") != tc.bak {
			t.Errorf("%s: .bak present = %v, want %v", tc.name, !tc.bak, tc.bak)
		}
	}
	if got := readFile(t, filepath.Join(dir, "edited", "plugin.ts.bak")); got != "mine\n" {
		t.Errorf("edited backup holds %q, want the user's file", got)
	}
}

// TestPluginTemplateRefresh: an update replaces only an outdated shipped
// template, never creates a file, and never touches an edited one.
func TestPluginTemplateRefresh(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name, before, after string
		changed             bool
	}{
		{"outdated", "old\n", "new\n", true},
		{"outdated-crlf", "old\r\n", "new\n", true},
		{"edited", "mine\n", "mine\n", false},
		{"current", "new\n", "new\n", false},
	} {
		path := filepath.Join(dir, tc.name+".ts")
		writeFile(t, path, tc.before)
		changed, err := fakeTemplate.refresh(path)
		if err != nil || changed != tc.changed {
			t.Errorf("%s: refresh = (%v, %v), want (%v, nil)", tc.name, changed, err, tc.changed)
		}
		if got := readFile(t, path); got != tc.after {
			t.Errorf("%s: content %q, want %q", tc.name, got, tc.after)
		}
		if exists(path + ".bak") {
			t.Errorf("%s: refresh left a .bak", tc.name)
		}
	}

	missing := filepath.Join(dir, "missing.ts")
	if changed, err := fakeTemplate.refresh(missing); err != nil || changed || exists(missing) {
		t.Errorf("missing: refresh = (%v, %v), exists=%v; want nothing created", changed, err, exists(missing))
	}
}

// TestPluginTemplateRemove: uninstall removes any shipped version, plus the
// .bak an older init left beside it, and keeps edited files.
func TestPluginTemplateRemove(t *testing.T) {
	dir := t.TempDir()

	outdated := filepath.Join(dir, "outdated.ts")
	writeFile(t, outdated, "old\n")
	writeFile(t, outdated+".bak", "old\n")
	if !fakeTemplate.remove(outdated) || exists(outdated) || exists(outdated+".bak") {
		t.Error("an outdated template and its shipped .bak should both be removed")
	}

	current := filepath.Join(dir, "current.ts")
	writeFile(t, current, "new\n")
	writeFile(t, current+".bak", "mine\n")
	if !fakeTemplate.remove(current) || exists(current) {
		t.Error("the current template should be removed")
	}
	if !exists(current + ".bak") {
		t.Error("a .bak holding the user's own edits must stay")
	}

	edited := filepath.Join(dir, "edited.ts")
	writeFile(t, edited, "mine\n")
	if fakeTemplate.remove(edited) || !exists(edited) {
		t.Error("an edited plugin must stay")
	}

	if fakeTemplate.remove(filepath.Join(dir, "nope.ts")) {
		t.Error("a missing file is a no-op")
	}
}

func isolatePluginHomes(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, ".pi", "agent"))
	t.Setenv("HERMES_HOME", filepath.Join(home, ".hermes"))
	return home
}

// TestRefreshPluginsOnUpdate is the real-world case: a user who installed the
// OpenCode plugin with 0.1.74 (which OpenCode 2.x refuses to load) gets the
// current one with the next update, without re-running init.
func TestRefreshPluginsOnUpdate(t *testing.T) {
	isolatePluginHomes(t)
	old, err := os.ReadFile(filepath.Join("testdata", "opencode_plugin_0.1.74.ts"))
	if err != nil {
		t.Fatal(err)
	}
	op, _ := OpenCodePluginPath()
	writeFile(t, op, string(old))
	if got := PluginFileState("opencode", op); got != PluginOutdated {
		t.Fatalf("0.1.74 plugin state = %v, want PluginOutdated", got)
	}
	pi, _ := PiPluginPath()
	writeFile(t, pi, "// my own pi extension\n")
	hd, _ := HermesPluginDir()

	if !RefreshPluginsOnUpdate() {
		t.Fatal("refresh should settle")
	}
	if got := readFile(t, op); got != opencodePlugin {
		t.Error("the 0.1.74 OpenCode plugin was not replaced with the current template")
	}
	if PluginFileState("opencode", op) != PluginCurrent {
		t.Error("refreshed plugin should report PluginCurrent")
	}
	if got := readFile(t, pi); got != "// my own pi extension\n" {
		t.Error("an edited Pi extension must not be touched")
	}
	if exists(hd) {
		t.Error("refresh must not install Hermes, which was never installed")
	}
	if exists(op + ".bak") {
		t.Error("refresh must not leave a backup of a shipped template")
	}
}

// TestRefreshPluginsOnUpdateRetriesOnWriteError: a sandbox that denies the
// write must not mark the version as migrated.
func TestRefreshPluginsOnUpdateRetriesOnWriteError(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions and a non-root user")
	}
	isolatePluginHomes(t)
	op, _ := OpenCodePluginPath()
	writeFile(t, op, "old")
	tmpl := opencodeTemplate
	t.Cleanup(func() { opencodeTemplate = tmpl })
	opencodeTemplate.shipped = append([]string{sha("old")}, tmpl.shipped...)

	if err := os.Chmod(filepath.Dir(op), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Dir(op), 0o755) })
	if RefreshPluginsOnUpdate() {
		t.Error("a failed write must report unsettled so the refresh retries")
	}
	if got := readFile(t, op); got != "old" {
		t.Errorf("content %q, want the untouched file", got)
	}
}

// TestUninstallRemovesOutdatedPlugins: uninstall used to remove a plugin only
// when it matched the current template byte for byte, so an older version
// (and the .bak an earlier init wrote) stayed behind.
func TestUninstallRemovesOutdatedPlugins(t *testing.T) {
	isolatePluginHomes(t)
	old, err := os.ReadFile(filepath.Join("testdata", "opencode_plugin_0.1.74.ts"))
	if err != nil {
		t.Fatal(err)
	}
	op, _ := OpenCodePluginPath()
	writeFile(t, op, string(old))
	writeFile(t, op+".bak", string(old))
	pi, _ := PiPluginPath()
	writeFile(t, pi, "// my own pi extension\n")

	r, err := UninstallAgent(t.TempDir(), "opencode")
	if err != nil {
		t.Fatalf("UninstallAgent opencode: %v", err)
	}
	if exists(op) || exists(op+".bak") {
		t.Errorf("the 0.1.74 plugin and its .bak should be removed (report %+v)", r)
	}
	if _, err := UninstallAgent(t.TempDir(), "pi"); err != nil {
		t.Fatalf("UninstallAgent pi: %v", err)
	}
	if !exists(pi) {
		t.Error("an edited Pi extension must stay")
	}
}
