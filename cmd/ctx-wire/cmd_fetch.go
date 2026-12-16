package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"ctx-wire/internal/agent"
	"ctx-wire/internal/gain"
	"ctx-wire/internal/tee"
)

const minFetchPrefix = 8 // minimum hex prefix length accepted by fetch

// cmdFetch recovers the full scrubbed output that ctx-wire spooled for a
// truncated or failed command, addressed by the hash shown in the hint footer.
// The optional --lines A-B flag returns only lines A through B (1-based, inclusive,
// clamped to the actual line count).
func cmdFetch(args []string) int {
	if isHelpArg(args) || len(args) == 0 {
		printHelp(os.Stdout, helpDoc{
			usage:   []string{"ctx-wire fetch <hash> [--lines A-B | --match TEXT | --symbol NAME] [--context N]"},
			summary: "Recover the full scrubbed output ctx-wire spooled for a truncated/failed command.",
			flags: [][2]string{
				{"--match TEXT", "find literal text in the scrubbed output, with line numbers"},
				{"--symbol NAME", "locate declarations, including Go bodies when parseable (up to 1 MiB)"},
				{"--context N", "include N nearby lines around each match or declaration (0-50)"},
				{"--lines A-B", "return only lines A through B (1-based, inclusive; clamped to file length)"},
			},
			examples: []string{
				"ctx-wire fetch a1b2c3d4e5f6",
				"ctx-wire fetch a1b2c3d4e5f6 --lines 100-200",
				"ctx-wire fetch a1b2c3d4e5f6 --match error --context 5",
				"ctx-wire fetch a1b2c3d4e5f6 --symbol Parse",
			},
			notes: []string{
				"The output is already secret-scrubbed.",
				"Handles expire as the local store fills (about 200 files or 50 MiB). If a handle expires, read the source or repeat a safe query only.",
			},
		})
		return 0
	}

	o, err := parseFetch(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ctx-wire fetch:", err)
		return 2
	}
	caller := agent.Current()
	path, ok := tee.ResolveFor(o.hash, caller)
	if !ok {
		return fetchMiss(o.hash, caller)
	}
	owner, id := tee.Origin(path)
	if owner == "" {
		owner = caller
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return fetchMiss(o.hash, owner)
		}
		return failedLookup(owner, err)
	}
	defer f.Close()
	var n, lines int64
	switch o.kind {
	case "full":
		n, err = io.Copy(os.Stdout, f)
	case "range":
		lines, n, err = emitLines(f, os.Stdout, o.start, o.end)
		if err == nil && lines == 0 {
			size, _ := fmt.Fprintf(os.Stderr, "ctx-wire fetch: --lines %d-%d is beyond the end of the output\n", o.start, o.end)
			recordRecovery(owner, 0, "miss", int64(size), 0)
			return 0
		}
	default:
		var result string
		result, lines, err = searchSpool(f, o)
		if err == nil && lines == 0 {
			return failedLookup(owner, fmt.Errorf("no matches in scrubbed output"))
		}
		if err == nil {
			var written int
			written, err = io.WriteString(os.Stdout, result)
			n = int64(written)
		}
	}
	if err != nil && n == 0 {
		return failedLookup(owner, err)
	}
	recordRecovery(owner, id, o.kind, n, lines)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ctx-wire fetch:", err)
		return 1
	}
	return 0
}

func recordRecovery(owner string, id int64, kind string, n, lines int64) {
	if !gain.Enabled() {
		return
	}
	_ = gain.RecordFetch(owner, id, kind, n)
	// Keep the all-time counter for older clients. Miss diagnostics cost
	// context but are not bytes of recovered output.
	stats := tee.FetchStats{BytesReturned: n, LinesReturned: lines}
	switch kind {
	case "full":
		stats.Full = 1
	case "miss":
		stats.Miss, stats.BytesReturned = 1, 0
	default:
		stats.Ranged = 1
	}
	tee.IncrFetchStats(stats)
}

func failedLookup(owner string, err error) int {
	n, _ := fmt.Fprintln(os.Stderr, "ctx-wire fetch:", err)
	recordRecovery(owner, 0, "miss", int64(n), 0)
	return 1
}

func fetchMiss(hash, owner string) int {
	return failedLookup(owner, fmt.Errorf("no spooled output for %s (possibly evicted, re-read the source or repeat a safe query)", hash))
}

// emitLines streams selected lines even when an earlier line is a huge
// minified document. Preserve the existing LF-normalized range format.
func emitLines(r io.Reader, w io.Writer, start, end int) (int64, int64, error) {
	in := bufio.NewReaderSize(r, 32<<10)
	var lines, n int64
	for i := 1; i <= end; i++ {
		partial := false
		for {
			part, more, err := in.ReadLine()
			if err == io.EOF && !partial {
				return lines, n, nil
			}
			if err != nil && err != io.EOF {
				return lines, n, err
			}
			if i >= start {
				if !more {
					part = append(part, '\n')
				}
				written, werr := w.Write(part)
				n += int64(written)
				if werr != nil {
					return lines, n, werr
				}
				if !more {
					lines++
				}
			}
			if !more {
				break
			}
			partial = true
		}
	}
	return lines, n, nil
}

// parseLineRange parses "A-B" into (a, b) where a >= 1 and b >= a.
func parseLineRange(s string) (int, int, error) {
	parts := strings.SplitN(s, "-", 2)
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("want A-B (e.g. 10-20)")
	}
	a, err := strconv.Atoi(parts[0])
	if err != nil || a < 1 {
		return 0, 0, fmt.Errorf("start line must be a positive integer, got %q", parts[0])
	}
	b, err := strconv.Atoi(parts[1])
	if err != nil || b < 1 {
		return 0, 0, fmt.Errorf("end line must be a positive integer, got %q", parts[1])
	}
	if b < a {
		return 0, 0, fmt.Errorf("end line (%d) must be >= start line (%d)", b, a)
	}
	return a, b, nil
}

// isHexPrefix reports whether s consists entirely of lowercase hex characters
// (0-9, a-f). An empty string returns false.
func isHexPrefix(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
