package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ctx-wire/internal/gain"
	"ctx-wire/internal/tee"
)

func contextTest(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("CTX_WIRE_GAIN_FILE", filepath.Join(dir, "gain.jsonl"))
	t.Setenv("CTX_WIRE_GAIN", "1")
	t.Setenv("CTX_WIRE_TEE_DIR", filepath.Join(dir, "tee"))
	t.Setenv("CTX_WIRE_TEE", "")
	t.Setenv("CTX_WIRE_TELEMETRY_URL", "http://127.0.0.1:9/none")
	t.Setenv("CTX_WIRE_AGENT", "codex")
	t.Setenv("CTX_WIRE_TRUNCATE", "")
	t.Setenv("CTX_WIRE_ADAPTIVE", "")
	t.Setenv("CTX_WIRE_SHIM", "")
	t.Setenv(EnvSource, "hook")
	old := stdoutIsFile
	stdoutIsFile = func() bool { return false }
	t.Cleanup(func() { stdoutIsFile = old })
}

func TestSmallSearchKeepsAllMatchesAndCountsHints(t *testing.T) {
	contextTest(t)
	reg := mustRegistry(t)
	for _, agent := range []string{"codex", "claude"} {
		t.Setenv("CTX_WIRE_AGENT", agent)
		for _, count := range []int{6, 100} {
			p := filepath.Join(t.TempDir(), "results")
			var b strings.Builder
			for i := 1; i <= count; i++ {
				fmt.Fprintf(&b, "file.go:%d:func Result%d() {}\n", i, i)
			}
			input := b.String()
			if err := os.WriteFile(p, []byte(input), 0600); err != nil {
				t.Fatal(err)
			}
			out, errOut, hint, code, err := runBuffered(context.Background(), reg, reg.Find("rg x ."), "cat", []string{p}, "rg x .", "rg x .", tee.NewSpool("test"))
			if err != nil || code != 0 {
				t.Fatal(code, err)
			}
			if count == 6 && (out != input || hint != "") {
				t.Fatalf("negative compression: %s %s", out, hint)
			}
			if count == 100 && (!strings.Contains(hint, "ctx-wire fetch") || len(out) >= len(input)) {
				t.Fatalf("no reduction: %s", hint)
			}
			entries, err := gain.Entries(gain.Options{Agent: agent})
			if err != nil || len(entries) == 0 {
				t.Fatal(entries, err)
			}
			e := entries[len(entries)-1]
			if e.RawBytes != len(input) || e.EmittedBytes != len(out+errOut+withTrailingNewline(hint)) || (e.Offer != 0) != (count == 100) {
				t.Fatalf("gain disagrees with command: %+v", e)
			}
		}
	}
}

func TestAdaptiveReadRespectsConfiguredLimits(t *testing.T) {
	contextTest(t)
	reg := mustRegistry(t)
	start := time.Now().Add(-time.Hour).UnixNano()
	for i := range 8 {
		id := start + int64(i)
		if err := gain.RecordOutput(gain.Entry{Agent: "codex", Filter: "cat", Command: "cat test.go", Offer: id, RawBytes: 1000, EmittedBytes: 300}); err != nil {
			t.Fatal(err)
		}
		if i < 3 {
			if err := gain.RecordFetch("codex", id, "full", 1000); err != nil {
				t.Fatal(err)
			}
		}
	}
	file := filepath.Join(t.TempDir(), "test.go")
	src := "package p\n" + strings.Repeat("// some source text\n", 170) + "func Hidden() {}\n" + strings.Repeat("// later line\n", 100)
	if err := os.WriteFile(file, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		owner, level string
		wide         bool
	}{
		{"codex", "", true}, {"claude", "", false}, {"codex", "default", false}, {"codex", "aggressive", false},
	} {
		t.Setenv("CTX_WIRE_AGENT", c.owner)
		t.Setenv("CTX_WIRE_TRUNCATE", c.level)
		s, _, err := Capture(context.Background(), reg, "cat", []string{file})
		if err != nil {
			t.Fatal(err)
		}
		if c.wide != (s == src) {
			t.Fatalf("%+v full response=%v", c, s == src)
		}
		if c.owner == "claude" && (!strings.Contains(s, "172:Hidden") || !strings.Contains(s, "--lines 161-")) {
			t.Fatal("missing definition and range")
		}
	}
}

func TestStreamingAccountingIncludesRecoveryHint(t *testing.T) {
	contextTest(t)
	shrinkCeiling(t, 100, 30)
	out, errOut, code := runStream(t, "seq 1 800")
	s, err := gain.Summarize()
	if err != nil || code != 0 || !strings.Contains(errOut, "ctx-wire fetch") || s.EmittedBytes != int64(len(out+errOut)) {
		t.Fatalf("accounting: %v %d %q %+v", err, code, errOut, s)
	}
}

func TestRecoverEarlierFailureAndDiffSummary(t *testing.T) {
	contextTest(t)
	reg := mustRegistry(t)
	p := filepath.Join(t.TempDir(), "output")
	run := func(cmd, body, script string) string {
		t.Helper()
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		_, _, hint, _, err := runBuffered(context.Background(), reg, reg.Find(cmd), "sh", []string{"-c", script, "sh", p}, cmd, cmd, tee.NewSpool("test"))
		if err != nil {
			t.Fatal(err)
		}
		return hint
	}
	h := run("go test ./...", "--- FAIL: TestSignal\n  a_test.go:83: expected value\n"+strings.Repeat("verbose log noise\n", 470)+"FAIL\n", `cat "$1"; exit 1`)
	if !strings.Contains(h, "TestSignal") || !strings.Contains(h, "a_test.go:83") {
		t.Fatalf("failure lost: %q", h)
	}
	h = run("git diff --stat", strings.Repeat(" a.go |   5 +++++\n", 400)+" 400 files changed, 2000 insertions(+)\n", `cat "$1"`)
	if !strings.Contains(h, "400 files changed") {
		t.Fatalf("stat missing: %q", h)
	}
}

func TestNoSpoolDoesNotAdvertiseRecovery(t *testing.T) {
	contextTest(t)
	t.Setenv("CTX_WIRE_TEE", "0")
	reg := mustRegistry(t)
	p := filepath.Join(t.TempDir(), "example")
	if err := os.WriteFile(p, []byte(strings.Repeat("kept line\n", 280)), 0600); err != nil {
		t.Fatal(err)
	}
	s, _, err := Capture(context.Background(), reg, "cat", []string{p})
	if err != nil || !strings.Contains(s, "output unavailable") || strings.Contains(s, "spooled") || strings.Contains(s, "ctx-wire fetch") {
		t.Fatalf("invalid recovery %v %q", err, s)
	}
}
