package transcript

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCodexSessionsPairOnlyCompletedInScope(t *testing.T) {
	home := t.TempDir()
	project := filepath.Join(home, "repo")
	root := filepath.Join(home, "sessions", "2026", "12")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	rec := func(typ, payload string) {
		fmt.Fprintf(&b, "{\"timestamp\":\"2026-01-02T03:04:05Z\",\"type\":%q,\"payload\":%s}\n", typ, payload)
	}
	call := func(id, name, args string) {
		rec("response_item", fmt.Sprintf(`{"type":"function_call","call_id":%q,"name":%q,"arguments":%q}`, id, name, args))
	}
	result := func(id, text string) {
		rec("response_item", fmt.Sprintf(`{"type":"function_call_output","call_id":%q,"output":%q}`, id, text))
	}
	const good = "Chunk ID: abc\nWall time: 0.1 seconds\nProcess exited with code 0\nOriginal token count: 10\nOutput:\nhello"
	call("unknown", "exec_command", `{"cmd":"should-not-see"}`)
	result("unknown", good)
	rec("session_meta", fmt.Sprintf(`{"cwd":%q}`, project))
	call("c1", "exec_command", `{"cmd":"deploy --token supersecretvalue123","workdir":"child"}`)
	call("c2", "shell", `{"command":["/bin/zsh","-lc","git status"]}`)
	result("c2", good)
	b.WriteString("malformed\n")
	b.WriteString(strings.Repeat("x", 8<<20) + "\n")
	result("c1", `{"output":"failed: deploy --token supersecretvalue123","metadata":{"exit_code":1}}`)
	call("running", "exec_command", `{"cmd":"still going"}`)
	result("running", "Process running with session ID 19\nOutput:\nProcess exited with code 0")
	call("other", "shell_command", `{"command":"ignored","cwd":"../repo2"}`)
	result("other", good)
	call("non-shell", "browser", `{"cmd":"ignored"}`)
	result("non-shell", good)
	call("c3", "shell_command", `{"command":"echo correct"}`)
	rec("event_msg", `{"type":"exec_command_end","command":["sh","-c","echo correct"],"call_id":"c3","aggregated_output":"correct","exit_code":0}`)
	result("c3", good)
	rec("event_msg", `{"type":"exec_command_end","command":["sh","-c","another"],"call_id":"c4","aggregated_output":"another","exit_code":2}`)
	call("pending", "exec_command", `{"cmd":"ignored"}`)
	if err := os.WriteFile(filepath.Join(root, "rollout-demo.jsonl"), []byte(b.String()), 0600); err != nil {
		t.Fatal(err)
	}
	b.Reset()
	result("pending", good)
	if err := os.WriteFile(filepath.Join(root, "rollout-other.jsonl"), []byte(b.String()), 0600); err != nil {
		t.Fatal(err)
	}
	opts := Options{Project: project, CodexDir: home, MaxOutput: 33}
	got, err := (Codex{}).Execs(opts)
	if err != nil || len(got) != 4 {
		t.Fatalf("%v %#v", err, got)
	}
	if !got[0].IsError || got[0].Agent != "codex" || got[0].When.IsZero() || len(got[0].Output) > 33 || strings.Contains(got[0].Output+got[0].Command, "supersecret") {
		t.Fatalf("scrub or status: %+v", got[0])
	}
	if got[1].Command != "git status" || got[1].IsError || got[1].Output != "hello" || got[2].Output != "correct" || got[3].Command != "another" || !got[3].IsError {
		t.Fatal(got)
	}
	opts.Since = time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	if later, _ := (Codex{}).Execs(opts); len(later) != 0 {
		t.Fatal(later)
	}
}

func TestCodexResultEnvelope(t *testing.T) {
	for _, test := range []struct {
		raw  string
		ok   bool
		code int
	}{
		{`{"output":"abc","metadata":{"exit_code":1}}`, true, 1},
		{`"Exit code: 0\r\nOutput:\r\nabc"`, true, 0},
		{`"Process running with session ID 17\nOutput:\nabc"`, false, 0},
		{`"Process exited with code 0\nOutput:\nabc"`, true, 0},
		{`"Unknown\nOutput:\nProcess exited with code 0\nOutput:\nabc"`, false, 0},
		{`{"output":"abc"}`, false, 0},
	} {
		body, code, ok := codexResult(json.RawMessage(test.raw))
		if ok != test.ok || ok && (body != "abc" || code != test.code) {
			t.Fatalf("%s => %q %d %v", test.raw, body, code, ok)
		}
	}
}

func TestCodexProjectScope(t *testing.T) {
	base := t.TempDir()
	root, other := filepath.Join(base, "project"), filepath.Join(base, "other")
	for _, p := range []string{root, other} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(base, "logical")
	if err := os.Symlink(root, alias); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(other, filepath.Join(root, "outside")); err != nil {
		t.Skip(err)
	}
	scope := projectScope(root)
	if !scope(alias, "") || scope(root, "outside") || scope(root, "../other") || scope("", "relative") {
		t.Fatal("incorrect project boundary")
	}
}
