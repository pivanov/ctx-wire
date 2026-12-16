package gain

import "time"

// Recovery counts bytes actually returned by fetch in this time and agent
// selection. Historical aggregate fetch counters have neither axis, so they
// must never be subtracted from a selected window.
type Recovery struct {
	Full     int   `json:"full"`
	Targeted int   `json:"targeted"`
	Misses   int   `json:"misses"`
	Bytes    int64 `json:"bytes"`
}

func (r *Recovery) add(other Recovery) {
	r.Full += other.Full
	r.Targeted += other.Targeted
	r.Misses += other.Misses
	r.Bytes += other.Bytes
}

func (e Entry) recovery() Recovery {
	r := Recovery{Bytes: int64(e.EmittedBytes)}
	switch e.Fetch {
	case "full":
		r.Full++
	case "miss":
		r.Misses++
	default:
		r.Targeted++
	}
	return r
}

// NetSavedBytes includes expansions (gross savings clamp them to zero).
func (s *Summary) NetSavedBytes() int64 {
	return s.RawBytes - s.EmittedBytes - s.Recovery.Bytes
}

func (s *AgentStat) NetSavedBytes() int64 {
	return s.RawBytes - s.EmittedBytes - s.Recovery.Bytes
}

func netPercent(saved, raw int64) float64 {
	if raw == 0 {
		return 0
	}
	return float64(saved) * 100 / float64(raw)
}

// Activity is computed in the same pass as gain, from recent log entries
// only. Older archive totals carry no timestamps or hook evidence.
type Activity struct {
	LastHook string `json:"last_hook,omitempty"`
	Week     Window `json:"last_7_days"`
	Prior    Window `json:"previous_7_days"`
}

type Window struct {
	Commands int   `json:"commands"`
	RawBytes int64 `json:"raw_bytes"`
	NetBytes int64 `json:"net_saved_bytes"`
	Adaptive int   `json:"adaptive"`
}

func (a *Activity) observe(e Entry, now time.Time) {
	ts, err := time.Parse(time.RFC3339, e.TS)
	if err != nil || ts.After(now) {
		return
	}
	if e.Source == "hook" && e.Fetch == "" && e.TS > a.LastHook {
		a.LastHook = e.TS
	}
	age := now.Sub(ts)
	w := &a.Week
	if age >= 2*feedbackWindow {
		return
	}
	if age >= feedbackWindow {
		w = &a.Prior
	}
	if e.Fetch == "" {
		w.Commands++
		w.RawBytes += int64(e.RawBytes)
		if e.Adaptive {
			w.Adaptive++
		}
	}
	w.NetBytes += int64(e.RawBytes) - int64(e.EmittedBytes)
}
