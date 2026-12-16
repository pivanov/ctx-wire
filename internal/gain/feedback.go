package gain

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"slices"
	"time"
)

// Use the gain log itself as a rolling sample. No transcript access, daemon,
// separate database or extra writes on command execution. A short tail bounds
// the cost even on hosts with millions of entries. Missing data means default.
const (
	feedbackBytes   = 192 << 10
	feedbackWindow  = 7 * 24 * time.Hour
	feedbackSamples = 24
)

// MoreContext only relaxes a default cap, never tightens it. A series of
// ranges into one spool is one signal. Require repeated use across distinct
// reductions for this agent AND filter, and forget the signal as it ages.
func MoreContext(owner, filter string) bool {
	if (owner != "claude" && owner != "codex") || filter == "" || !Enabled() || os.Getenv("CTX_WIRE_ADAPTIVE") == "0" {
		return false
	}
	bases, err := gainBasePaths()
	if err != nil {
		return false
	}
	now := time.Now()
	since, until := now.Add(-feedbackWindow).UnixNano(), now.UnixNano()
	var ids []int64
	offers := make(map[int64]int)
	fetched := make(map[int64]int)
	for _, base := range bases {
		left := feedbackBytes
		for _, path := range []string{base, base + ".1"} {
			if left <= 0 {
				break
			}
			data := logTail(path, left)
			left -= len(data)
			for line := range bytes.SplitSeq(data, []byte{'\n'}) {
				if !bytes.Contains(line, []byte(`"offer":`)) && !bytes.Contains(line, []byte(`"adaptive":true`)) {
					continue
				}
				var e Entry
				if json.Unmarshal(line, &e) != nil || e.Agent != owner {
					continue
				}
				// A wider cap can remove the need for a spool entirely.
				// Count that as a quiet sample so old fetches age out even
				// when every widened response fits.
				if e.Adaptive && e.Filter == filter && e.Offer == 0 {
					if ts, err := time.Parse(time.RFC3339, e.TS); err == nil && ts.UnixNano() >= since && !ts.After(now) {
						ids = append(ids, ts.UnixNano())
					}
					continue
				}
				if e.Offer < since || e.Offer > until {
					continue
				}
				if e.Fetch != "" {
					if e.Fetch != "miss" && e.EmittedBytes > 0 {
						fetched[e.Offer] += e.EmittedBytes
					}
				} else if e.Filter == filter && e.SavedBytes > 0 {
					offers[e.Offer] = e.SavedBytes
				}
			}
		}
	}
	for id := range offers {
		ids = append(ids, id)
	}
	if len(ids) < 8 {
		return false
	}
	slices.Sort(ids)
	ids = ids[max(0, len(ids)-feedbackSamples):]
	recovered := 0
	for _, id := range ids {
		// Looking up a tiny symbol is an efficient use of the index. Only
		// widen the default if recovery ate a material share of the saving.
		if saved := offers[id]; saved > 0 && fetched[id] >= (saved+3)/4 {
			recovered++
		}
	}
	return recovered >= 3 && recovered*4 >= len(ids)
}

func logTail(path string, limit int) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil
	}
	offset := st.Size() - int64(limit)
	start := offset
	if start < 0 {
		start = 0
	}
	b := make([]byte, st.Size()-start)
	if _, err := io.ReadFull(io.NewSectionReader(f, start, int64(len(b))), b); err != nil {
		return nil
	}
	if offset > 0 {
		_, b, _ = bytes.Cut(b, []byte{'\n'})
	}
	return b
}
