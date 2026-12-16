package install

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// pluginTemplate is a plugin file ctx-wire writes verbatim from an embedded
// template (OpenCode, Pi, Hermes). Hosts load these files directly, so a fix to
// a template reaches a user only when the file on disk is rewritten.
//
// shipped lists the SHA-256 of every version of the template ever released,
// the current one included. A file whose content matches one of them was
// written by ctx-wire and never edited, so ctx-wire may replace it on update
// and remove it on uninstall. Anything else was edited by hand and is left
// alone. When a template changes, append the new hash
// (TestPluginTemplatesListTheirOwnHash prints it) and never drop an old one:
// users still have those files on disk.
type pluginTemplate struct {
	content string
	shipped []string
}

var (
	opencodeTemplate = pluginTemplate{content: opencodePlugin, shipped: []string{
		"b5cc671013064113ce4059608cd7a9d70e1e298650265e3267062048a3cffc8d", // 0.1.0
		"6a4f3084f62f7e04d00523dc029fd43d760a098dced10703f1681bca15d5b9cf", // e37a716
		"430556af2028f07beb19f11b128e450610a742f8dc81d742fda4ea2bf797e0b1", // 0.1.2
		"3a84145a579957b005f6d3907915c8dc21e724dcbe0b744f22df3ad189720098", // 0.1.74: OpenCode 2.x cannot load it
		"181d85ff4bf8b1d5b2634c1dae97c232a59af95ee7a1b648bcf2c15b174bac0d", // OpenCode 1.x + 2.x
	}}
	piTemplate = pluginTemplate{content: piPlugin, shipped: []string{
		"b15876a9e7d43b0f22d87fdf2ffd58ca25e81f0b6c563c8afc839b2d0883a694", // 0.1.0
		"d5e9006a0f3b7fc5d7e620ff5578bb654fa6b3a0ac1e1f2af688cdfe57bddd80", // e37a716
		"dd922673e74b63af046ce64fa0c11579484fc140a78d99bf31de2c92756ef0e3", // 0.1.2
		"eddc10dc25256cee49a9b41a266ecb585cae126aa9afadd5db991ef7fc6f9693", // 0.1.74: PowerShell
	}}
	hermesInitTemplate = pluginTemplate{content: hermesPluginInit, shipped: []string{
		"03c0e28843417efb18325c2407d6d5606f849c43077332cec05c0efa5275aaf3", // 0.1.0
		"4b6624f7ce3d4a12eb93518beaf4638be61c15bdf254c3532dd4b11bea411206", // 0.1.2
	}}
	hermesManifestTemplate = pluginTemplate{content: hermesPluginManifest, shipped: []string{
		"7d6044eef652bb4c4da247e3da2d5a6a4f5c18f5599a1b872d586e43b11dde71", // 0.1.0
	}}
)

// PluginState classifies a plugin file on disk against its template.
type PluginState int

const (
	// PluginMissing: no file, or it could not be read.
	PluginMissing PluginState = iota
	// PluginCurrent: exactly this build's template.
	PluginCurrent
	// PluginOutdated: an older template ctx-wire shipped, never edited.
	PluginOutdated
	// PluginEdited: changed by hand (or not ctx-wire's file at all).
	PluginEdited
)

// state classifies content. Hashes are of LF text and both sides are
// normalized, so an editor that saved the file with CRLF is not an edit, and a
// Windows checkout that embeds CRLF templates still recognizes its own.
func (t pluginTemplate) state(content []byte) PluginState {
	text := lf(string(content))
	if text == lf(t.content) {
		return PluginCurrent
	}
	if slices.Contains(t.shipped, templateHash(text)) {
		return PluginOutdated
	}
	return PluginEdited
}

func lf(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

// templateHash is the shipped-list key for a template: SHA-256 of its LF text.
func templateHash(s string) string {
	sum := sha256.Sum256([]byte(lf(s)))
	return hex.EncodeToString(sum[:])
}

func (t pluginTemplate) stateOf(path string) PluginState {
	data, err := os.ReadFile(path)
	if err != nil {
		return PluginMissing
	}
	return t.state(data)
}

// install writes the template to path (creating parent dirs) and reports
// whether the file changed. An up-to-date file is left untouched. The previous
// file is kept as path.bak only when it was edited by hand: a template
// ctx-wire shipped is reproducible and not worth the clutter.
func (t pluginTemplate) install(path string) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	state := t.stateOf(path)
	if state == PluginCurrent {
		return false, nil
	}
	return true, writeAtomic(path, []byte(t.content), state == PluginEdited)
}

// refresh replaces an outdated template with the current one. It never creates
// a missing file (the user uninstalled it) and never touches an edited one.
// err is non-nil only when the file exists but could not be read or written.
func (t pluginTemplate) refresh(path string) (bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if t.state(data) != PluginOutdated {
		return false, nil
	}
	return true, writeAtomic(path, []byte(t.content), false)
}

// remove deletes path when it holds any template ctx-wire shipped, along with
// the path.bak an older init left beside it when that is one too. An edited
// file stays. Reports whether path was removed.
func (t pluginTemplate) remove(path string) bool {
	if s := t.stateOf(path); s != PluginCurrent && s != PluginOutdated {
		return false
	}
	if os.Remove(path) != nil {
		return false
	}
	if s := t.stateOf(path + ".bak"); s == PluginCurrent || s == PluginOutdated {
		_ = os.Remove(path + ".bak")
	}
	return true
}

// managedPlugin pairs a template with where it lives for one agent.
type managedPlugin struct {
	agent    string
	path     string
	template pluginTemplate
}

// managedPlugins resolves every plugin file ctx-wire may have installed. An
// agent whose location cannot be resolved is skipped.
func managedPlugins() []managedPlugin {
	var out []managedPlugin
	if p, err := OpenCodePluginPath(); err == nil {
		out = append(out, managedPlugin{"opencode", p, opencodeTemplate})
	}
	if p, err := PiPluginPath(); err == nil {
		out = append(out, managedPlugin{"pi", p, piTemplate})
	}
	if dir, err := HermesPluginDir(); err == nil {
		out = append(out,
			managedPlugin{"hermes", filepath.Join(dir, "__init__.py"), hermesInitTemplate},
			managedPlugin{"hermes", filepath.Join(dir, "plugin.yaml"), hermesManifestTemplate})
	}
	return out
}

// PluginFileState reports how the plugin file at path compares to this build's
// template for agent (opencode, pi, hermes). An agent without a plugin template
// reports PluginMissing.
func PluginFileState(agent, path string) PluginState {
	for _, m := range managedPlugins() {
		if m.agent == agent && filepath.Base(m.path) == filepath.Base(path) {
			return m.template.stateOf(path)
		}
	}
	return PluginMissing
}

// RefreshPluginsOnUpdate rewrites every plugin file that still holds an older
// template ctx-wire shipped, so a plugin fix reaches existing installs with the
// update itself instead of waiting for the user to re-run init. OpenCode 2.x,
// for one, could not load the plugin 0.1.74 and earlier wrote. Missing and
// edited files are left alone. settled is false only on an I/O error (a
// sandboxed agent denying the write), so the refresh retries on a later run.
func RefreshPluginsOnUpdate() (settled bool) {
	settled = true
	for _, m := range managedPlugins() {
		if _, err := m.template.refresh(m.path); err != nil {
			settled = false
		}
	}
	return settled
}

// SyncOnUpdate runs every migration a new ctx-wire version owes existing
// installs. selfupdate.MaybeRunPostUpdate calls it once per version and
// retries it until it reports settled; each step is idempotent.
func SyncOnUpdate() (settled bool) {
	codex := SyncCodexWritableRootOnUpdate()
	plugins := RefreshPluginsOnUpdate()
	hooks := refreshAgentHooks()
	return codex && plugins && hooks
}
