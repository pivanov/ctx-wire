package gain

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestAdaptiveEvidenceIsRecentDistinctAndScoped(t *testing.T) {
	path := useTempLog(t)
	t.Setenv("CTX_WIRE_ADAPTIVE", "")
	first := time.Now().Add(-time.Hour).UnixNano()
	emit := func(id int64) {
		t.Helper()
		if err := RecordOutput(Entry{Command: "rg -n foo", Agent: "claude", Filter: "rg", Source: "hook", Offer: id, RawBytes: 1200, EmittedBytes: 300}); err != nil {
			t.Fatal(err)
		}
	}
	fetch := func(id int64, kind string, n int64) {
		t.Helper()
		if err := RecordFetch("claude", id, kind, n); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 7 {
		emit(first + int64(i))
	}
	for range 5 {
		fetch(first, "range", 50)
	}
	fetch(first+1, "full", 1200)
	fetch(first+2, "miss", 0)
	fetch(first+2, "range", 0)
	if MoreContext("claude", "rg") {
		t.Fatal("too few examples")
	}
	emit(first + 7)
	if MoreContext("claude", "rg") {
		t.Fatal("counted misses, empty results or repeat fetches")
	}
	stale := time.Now().Add(-feedbackWindow - time.Hour).UnixNano()
	emit(stale)
	fetch(stale, "match", 20)
	if MoreContext("claude", "rg") {
		t.Fatal("used stale samples")
	}
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	fetch(first+2, "match", 20)
	if MoreContext("claude", "rg") {
		t.Fatal("tiny targeted fetch should not widen the cap")
	}
	fetch(first+2, "range", 210)
	if !MoreContext("claude", "rg") {
		t.Fatal("lost feedback across rotation")
	}
	if MoreContext("codex", "rg") || MoreContext("claude", "cat") || MoreContext("", "rg") {
		t.Fatal("feedback leaked between agents or filters")
	}
	t.Setenv("CTX_WIRE_ADAPTIVE", "0")
	if MoreContext("claude", "rg") {
		t.Fatal("ignored adaptive opt-out")
	}
	t.Setenv("CTX_WIRE_ADAPTIVE", "1")
	t.Setenv(envDisable, "0")
	if MoreContext("claude", "rg") {
		t.Fatal("ignored disabled log")
	}
	t.Setenv(envDisable, "1")
	for range 5 {
		if err := RecordOutput(Entry{Command: "rg -n foo", Agent: "claude", Filter: "rg", Source: "hook", Adaptive: true, RawBytes: 1200, EmittedBytes: 1200}); err != nil {
			t.Fatal(err)
		}
	}
	if MoreContext("claude", "rg") {
		t.Fatal("quiet widened responses did not age out earlier fetches")
	}
	for i := range feedbackSamples {
		emit(first + 100 + int64(i))
	}
	if MoreContext("claude", "rg") {
		t.Fatal("old behavior never decays")
	}
}

func TestRecoveryCostsSurviveRotationAndClear(t *testing.T) {
	path := useTempLog(t)
	old := maxGainLogSize
	maxGainLogSize = 450
	t.Cleanup(func() { maxGainLogSize = old })
	for i := range 32 {
		if err := RecordWithMeta("cat file", "cat", "filtered", "codex", "hook", 1200, 300, 0); err != nil {
			t.Fatal(err)
		}
		if err := RecordFetch("codex", int64(i), "full", 1200); err != nil {
			t.Fatal(err)
		}
	}
	if err := RecordFetch("claude", 0, "miss", 0); err != nil {
		t.Fatal(err)
	}
	s, err := Summarize()
	if err != nil {
		t.Fatal(err)
	}
	if s.Commands != 32 || s.SavedBytes != 32*900 || s.NetSavedBytes() != -32*300 || s.Recovery.Full != 32 || s.Recovery.Misses != 1 || s.ByAgent[0].NetSavedBytes() != s.NetSavedBytes() {
		t.Fatalf("bad recovery accounting: %+v", s)
	}
	out := Format(s)
	if !strings.Contains(out, "-9.4 KB") || !strings.Contains(out, "-25.0%") {
		t.Fatal(out)
	}
	data, err := FormatJSON(s, nil)
	if err != nil || !strings.Contains(data, `"net_saved_bytes": -9600`) || !strings.Contains(data, `"net_saved_tokens": -2400`) {
		t.Fatalf("json: %v %s", err, data)
	}
	entries, err := Entries(Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Fetch != "" {
			t.Fatal("fetch counted as command")
		}
	}
	if err := Clear(); err != nil {
		t.Fatal(err)
	}
	after, _ := Summarize()
	if after.NetSavedBytes() != 0 || after.Recovery != (Recovery{}) || MoreContext("codex", "cat") {
		t.Fatalf("stale after clear %s", path)
	}
}

func TestSelectedRecoveryWindows(t *testing.T) {
	path := useTempLog(t)
	now := time.Now().UTC().Truncate(time.Second)
	var log strings.Builder
	for _, c := range []struct {
		age   time.Duration
		ag    string
		fetch bool
		n     int
	}{
		{time.Hour, "claude", false, 200}, {time.Hour, "claude", true, 100},
		{time.Hour, "codex", false, 900}, {8 * 24 * time.Hour, "claude", false, 300},
		{8 * 24 * time.Hour, "claude", true, 200},
	} {
		e := Entry{TS: now.Add(-c.age).Format(time.RFC3339), Agent: c.ag, EmittedBytes: c.n, Source: "hook", Command: "rg x", RawBytes: 1000, SavedBytes: 1000 - c.n}
		if c.fetch {
			e.Fetch = "range"
			e.Command = "ctx-wire fetch"
			e.Source = ""
			e.RawBytes = 0
		}
		b, _ := json.Marshal(e)
		fmt.Fprintln(&log, string(b))
	}
	if err := os.WriteFile(path, []byte(log.String()), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := SummarizeWithOptions(Options{Agent: "claude", now: now})
	if err != nil || s.Commands != 2 || s.NetSavedBytes() != 1200 || s.Recovery.Targeted != 2 || s.ByAgent[0].Activity.Prior.NetBytes != 500 || s.ByAgent[0].Activity.Week.NetBytes != 700 {
		t.Fatalf("all: %+v %v", s, err)
	}
	s, err = SummarizeWithOptions(Options{Agent: "claude", Since: now.Add(-2 * time.Hour), now: now})
	if err != nil || s.Commands != 1 || s.NetSavedBytes() != 700 || s.Recovery.Targeted != 1 || s.ByAgent[0].Activity.Prior.Commands != 0 {
		t.Fatalf("scoped: %+v %v", s, err)
	}
}
