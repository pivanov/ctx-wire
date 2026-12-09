package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInstallOpenCode(t *testing.T) {
	// Nested plugin dir does not exist yet.
	path := filepath.Join(t.TempDir(), "opencode", "plugins", "ctx-wire.ts")

	changed, err := InstallOpenCode(path)
	if err != nil {
		t.Fatalf("InstallOpenCode: %v", err)
	}
	if !changed {
		t.Fatal("expected changed=true on first install")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("plugin not written: %v", err)
	}
	got := string(data)
	// One default definition for both plugin APIs: 1.x reads id + server, 2.x
	// reads id + setup. 2.x rejects a bare function default ("Expected object").
	for _, want := range []string{
		`export default {`,
		`id: "ctx-wire"`,
		`server: async`,
		`setup: async`,
		`"tool.execute.before"`,
		`api.tool.hook("execute.before"`,
		`"rewrite", "--agent", "opencode"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("plugin is missing %q", want)
		}
	}

	// Idempotent: an up-to-date plugin is left alone.
	if changed, err := InstallOpenCode(path); err != nil || changed {
		t.Errorf("second install: changed=%v err=%v, want (false, nil)", changed, err)
	}

	// A drifted plugin is rewritten.
	if err := os.WriteFile(path, []byte("// stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := InstallOpenCode(path); err != nil || !changed {
		t.Errorf("drifted install: changed=%v err=%v, want (true, nil)", changed, err)
	}
}

// openCodePluginCheck loads the plugin the way each OpenCode major does and
// drives its hook against a fake ctx-wire.
const openCodePluginCheck = `
const mod = await import(process.argv[2])
const def = mod.default
const fail = (m) => { console.error(m); process.exit(1) }
// 2.x decodes the default as an object (a function fails "Expected object"), and
// 1.x before readV1Plugin would call any other export as a function.
if (typeof def !== "object" || def === null) fail("default must be a plain object")
const named = Object.keys(mod).filter((k) => k !== "default")
if (named.length) fail("unexpected named exports: " + named)
if (def.id !== "ctx-wire") fail("id = " + def.id)
if (typeof def.server !== "function") fail("server must be a function (1.x)")
if (typeof def.setup !== "function") fail("setup must be a function (2.x)")

// 1.x: server(input) returns hooks; tool.execute.before edits output.args.
const hooks = await def.server({})
const out = { args: { command: "git status", timeout: 5000 } }
await hooks["tool.execute.before"]({ tool: "bash" }, out)
if (out.args.command !== "ctx-wire run --agent opencode git status" || out.args.timeout !== 5000)
  fail("1.x hook: " + JSON.stringify(out))

// 2.x: setup(api) registers execute.before; the event's input is replaced, so
// every other field must survive.
let before
await def.setup({ tool: { hook: async (name, fn) => {
  if (name !== "execute.before") fail("hook name " + name)
  before = fn
  return { dispose: async () => {} }
} } })
if (!before) fail("2.x registered no hook")
const event = { tool: "shell", input: { command: "git status", workdir: "/w", timeout: 7, background: true } }
await before(event)
const want = { command: "ctx-wire run --agent opencode git status", workdir: "/w", timeout: 7, background: true }
if (JSON.stringify(event.input) !== JSON.stringify(want)) fail("2.x hook: " + JSON.stringify(event.input))

// Other tools pass through untouched.
const other = { tool: "read", input: { command: "git status" } }
await before(other)
if (other.input.command !== "git status") fail("non-shell tool rewritten")
console.log("ok")
`

// TestOpenCodePluginLoadsOnBothMajors runs the embedded plugin in Bun (OpenCode's
// runtime) when Bun is installed. The real loaders were exercised by hand on
// OpenCode 2.5.0; this pins the shape and the hook wiring both rely on.
func TestOpenCodePluginLoadsOnBothMajors(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake ctx-wire is a POSIX shell script")
	}
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("bun not installed")
	}
	dir := t.TempDir()
	plugin := filepath.Join(dir, "ctx-wire.ts")
	check := filepath.Join(dir, "check.mjs")
	fake := filepath.Join(dir, "bin", "ctx-wire")
	if err := os.MkdirAll(filepath.Dir(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		plugin: opencodePlugin,
		check:  openCodePluginCheck,
		// rewrite --agent opencode <cmd>: wrap it the way the real binary does.
		fake: "#!/bin/sh\n[ \"$1\" = version ] && { echo test; exit 0; }\necho \"ctx-wire run --agent opencode $4\"\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(bun, check, plugin)
	cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(fake)+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("plugin check failed: %v\n%s", err, out)
	}
}
