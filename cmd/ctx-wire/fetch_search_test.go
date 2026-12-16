package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ctx-wire/internal/gain"
	"ctx-wire/internal/tee"
)

func TestTargetedFetchScopesAndAccounting(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CTX_WIRE_TEE_DIR", dir)
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("CTX_WIRE_GAIN_FILE", filepath.Join(dir, "gain.jsonl"))
	t.Setenv("CTX_WIRE_GAIN", "1")
	t.Setenv("CTX_WIRE_AGENT", "")
	t.Setenv("CTX_WIRE_AGENT_DETECT", "0")
	const body = "package example\n\nfunc Start() {\n println(123)\n}\n\nfunc End() {}\n"
	spool := tee.NewSpool("test")
	_, _ = spool.Write([]byte(body))
	path, ok := spool.FinalizeFor(true, "codex")
	if !ok {
		t.Fatal("no spool")
	}
	id := tee.Handle(path)
	for _, c := range []struct {
		args []string
		want string
		code int
	}{
		{[]string{"--match", "func", "--context", "1"}, "2: \n3: func Start() {\n4:  println(123)\n--\n6: \n7: func End() {}\n", 0},
		{[]string{"--match=func", "--context=2"}, "1: package example\n2: \n3: func Start() {\n4:  println(123)\n5: }\n6: \n7: func End() {}\n", 0},
		{[]string{"--symbol", "Start"}, "3: func Start() {\n4:  println(123)\n5: }\n", 0},
		{[]string{"--lines=3-4"}, "func Start() {\n println(123)\n", 0},
		{[]string{"--match", "unfindable"}, "", 1},
		{[]string{"--match", "."}, "", 1},
		{nil, body, 0},
	} {
		var rc int
		stdout, stderr := captureStdio(t, func() { rc = cmdFetch(append([]string{id}, c.args...)) })
		if rc != c.code || stdout != c.want {
			t.Fatalf("args %v: got (%d %q %q), expected (%d %q)", c.args, rc, stdout, stderr, c.code, c.want)
		}
	}
	s, err := gain.SummarizeWithOptions(gain.Options{Agent: "codex"})
	if err != nil || s.Commands != 0 || s.Recovery.Full != 1 || s.Recovery.Targeted != 4 || s.Recovery.Misses != 2 || s.NetSavedBytes() >= 0 {
		t.Fatalf("summary: %+v %v", s, err)
	}
	log, err := os.ReadFile(filepath.Join(dir, "gain.jsonl"))
	if err != nil || strings.Contains(string(log), id) || strings.Contains(string(log), "Start") {
		t.Fatalf("search content in log: %v %q", err, log)
	}
}

func TestFetchInvalidRequests(t *testing.T) {
	for _, args := range [][]string{{"--symbol", ""}, {"--match", ""}, {"--context", "1"}, {"--match", "foo", "--context", "-1"}, {"--symbol", "Foo", "--context", "51"}, {"--symbol", "Foo", "--lines=1-2"}, {"--lines=1-2", "--lines=3-4"}, {"--match", "foo", "--symbol", "bar"}, {"--match"}} {
		if _, err := parseFetch(append([]string{"deadbeef"}, args...)); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestFetchSearchIsBounded(t *testing.T) {
	for _, line := range []string{"match\n", strings.Repeat("x", 700) + "match\n"} {
		out, n, err := searchSpool(strings.NewReader(strings.Repeat(line, 300)), fetchOptions{kind: "match", query: "match"})
		if err != nil || n > 160 || len(out) > 32<<10 || !strings.Contains(out, fmt.Sprintf("resume with --lines %d-", n+1)) {
			t.Fatalf("bad cap: %v, %d lines, %d bytes", err, n, len(out))
		}
	}
}

func TestFetchLargeLines(t *testing.T) {
	for _, size := range []int{(32 << 10) - 82, 32 << 10, 2 << 20} {
		huge := strings.Repeat("x", size-2) + "needle"
		body := huge + "\r\nnext needle\n"
		s, n, err := searchSpool(strings.NewReader(body), fetchOptions{kind: "match", query: "needle"})
		if err != nil || n != 2 || !strings.Contains(s, "2: next needle") || len(s) > 32<<10 {
			t.Fatalf("size %d: %v, %d lines, %d bytes", size, err, n, len(s))
		}
		var b strings.Builder
		lines, count, err := emitLines(strings.NewReader(body), &b, 2, 2)
		if err != nil || lines != 1 || b.String() != "next needle\n" || int64(b.Len()) != count {
			t.Fatal(lines, count, err)
		}
		b.Reset()
		text := huge[:size]
		lines, count, err = emitLines(strings.NewReader(text), &b, 1, 1)
		if err != nil || lines != 1 || b.String() != text+"\n" || int64(b.Len()) != count {
			t.Fatal(lines, count, err)
		}
	}
}
