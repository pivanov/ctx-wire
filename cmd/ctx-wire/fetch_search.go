package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"

	"ctx-wire/internal/contextview"
)

type fetchOptions struct {
	hash, kind, query   string
	start, end, context int
}

func parseFetch(args []string) (fetchOptions, error) {
	o := fetchOptions{kind: "full"}
	hasContext := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") {
			if o.hash != "" {
				return o, fmt.Errorf("too many arguments")
			}
			o.hash = strings.ToLower(strings.TrimSpace(arg))
			continue
		}
		key, value, set := strings.Cut(arg, "=")
		switch key {
		case "--lines", "--context", "--match", "--symbol":
		default:
			return o, fmt.Errorf("unknown option %q", key)
		}
		if !set {
			i++
			if i == len(args) {
				return o, fmt.Errorf("%s requires a value", key)
			}
			value = args[i]
		}
		if key == "--context" {
			n, err := strconv.Atoi(value)
			if err != nil || n < 0 || n > 50 || hasContext {
				return o, fmt.Errorf("specify --context once with a value from 0 to 50")
			}
			hasContext, o.context = true, n
			continue
		}
		if o.kind != "full" {
			return o, fmt.Errorf("choose one of --lines, --match or --symbol")
		}
		if key == "--lines" {
			start, end, err := parseLineRange(value)
			if err != nil {
				return o, err
			}
			o.kind, o.start, o.end = "range", start, end
			continue
		}
		if value == "" || len(value) > 4096 || strings.ContainsAny(value, "\r\n") {
			return o, fmt.Errorf("%s requires non-empty, single-line text up to 4096 bytes", key)
		}
		o.kind, o.query = key[2:], value
	}
	if hasContext && o.kind != "match" && o.kind != "symbol" {
		return o, fmt.Errorf("--context requires --match or --symbol")
	}
	if o.hash == "" {
		return o, fmt.Errorf("missing hash argument")
	}
	if len(o.hash) < minFetchPrefix || len(o.hash) > 64 || !isHexPrefix(o.hash) {
		return o, fmt.Errorf("invalid output handle")
	}
	return o, nil
}

// searchSpool visits the stored, scrubbed bytes only. Merge overlapping windows,
// number lines for follow-up --lines requests, and stop before a common pattern
// sends an entire log back into context.
func searchSpool(r io.Reader, o fetchOptions) (string, int64, error) {
	var defs map[int]int
	if o.kind == "symbol" {
		data, err := io.ReadAll(io.LimitReader(r, contextview.MaxSource+1))
		if err != nil {
			return "", 0, err
		}
		if len(data) > contextview.MaxSource {
			return "", 0, fmt.Errorf("symbol lookup limited to 1 MiB, use --match")
		}
		text := string(data)
		defs = map[int]int{}
		for _, d := range contextview.Symbols(text) {
			if d.Name == o.query {
				defs[d.Line] = max(d.Line, d.End)
			}
		}
		r = strings.NewReader(text)
	}

	const maxLines, maxBytes = 160, 32 << 10
	var out strings.Builder
	var lines int64
	// At most 50 preceding lines, with individual entries bounded too.
	ring := make([]string, o.context+1)
	in := bufio.NewReaderSize(r, maxBytes)
	last, through, n := 0, 0, 0
	for {
		s, found, err := readSearchLine(in, []byte(o.query), maxBytes-96)
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", 0, err
		}
		n++
		hit := defs[n]
		if defs == nil && found {
			hit = n
		}
		ring[n%len(ring)] = s
		if hit > 0 {
			through = max(through, hit+o.context)
		}
		if n > through {
			continue
		}
		for i := max(last+1, n-o.context); i <= n; i++ {
			ln := ring[i%len(ring)]
			if lines >= maxLines || out.Len()+len(ln)+80 > maxBytes {
				fmt.Fprintf(&out, "[more results omitted, resume with --lines %d-%d]\n", i, i+maxLines-1)
				return out.String(), lines, nil
			}
			if last != 0 && i > last+1 {
				out.WriteString("--\n")
			}
			fmt.Fprintf(&out, "%d: %s\n", i, ln)
			last = i
			lines++
		}
	}
	return out.String(), lines, nil
}

// A single long line must neither consume the whole result budget nor hide
// matches that follow it. Carry a short overlap for split literal matches.
func readSearchLine(r *bufio.Reader, needle []byte, maxBytes int) (string, bool, error) {
	part, more, err := r.ReadLine()
	if err != nil {
		return "", false, err
	}
	hit := bytes.Contains(part, needle)
	if !more && len(part) <= maxBytes {
		return string(part), hit, nil
	}
	var overlap []byte
	for more {
		if !hit {
			n := min(len(part), len(needle)-1)
			overlap = append(overlap[:0], part[len(part)-n:]...)
		}
		part, more, err = r.ReadLine()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", false, err
		}
		if !hit {
			hit = bytes.Contains(part, needle) || bytes.Contains(append(overlap, part[:min(len(part), len(needle)-1)]...), needle)
		}
	}
	return "[long line omitted, use --lines]", hit, nil
}
