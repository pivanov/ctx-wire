package gain

import (
	"fmt"
	"math"
	"strings"

	"ctx-wire/internal/ui"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/lipgloss/table"
)

// Format renders a human-readable summary report.
func Format(s *Summary) string {
	return FormatStyled(s, false)
}

// FormatStyled renders a human-readable summary report. When color is true,
// ANSI styling is used for terminal output; callers should disable it for pipes.
func FormatStyled(s *Summary, color bool) string {
	return FormatThemed(s, ui.New(color, true, nil))
}

// FormatThemed renders a human-readable summary report with the provided theme.
func FormatThemed(s *Summary, theme ui.Theme) string {
	var b strings.Builder
	gt := gainTheme{Theme: theme}
	fmt.Fprintf(&b, "%s\n", gt.Heading("ctx-wire gain: summary"))
	for _, h := range s.Integrations {
		fmt.Fprintf(&b, "%s  %s · %s\n", gt.Section.Render(h.Agent), h.Configuration, h.Traffic)
	}
	if s.Commands == 0 && s.Recovery == (Recovery{}) {
		message := "No commands recorded yet. Use `ctx-wire init <agent>` to get started."
		if len(s.Integrations) > 0 {
			message = "No commands recorded here yet. Check again after your next session."
		}
		if !Enabled() {
			message = "Gain logging is disabled by CTX_WIRE_GAIN=0."
		}
		fmt.Fprintf(&b, "\n%s\n", gt.Dim.Render(message))
		return b.String()
	}
	b.WriteByte('\n')
	fmt.Fprintf(&b, "%s\n", gt.Field("Total commands", gt.Number.Render(fmt.Sprintf("%d", s.Commands))))
	fmt.Fprintf(&b, "%s\n", gt.Field("Raw bytes", gt.Number.Render(ui.HumanBytes(s.RawBytes))))
	fmt.Fprintf(&b, "%s\n", gt.Field("Emitted bytes", gt.Number.Render(ui.HumanBytes(s.EmittedBytes))))
	if r := s.Recovery; r != (Recovery{}) {
		fmt.Fprintf(&b, "%s  (%d full, %d targeted, %d missed)\n", gt.Field("Fetch cost", gt.Number.Render(ui.HumanBytes(r.Bytes))), r.Full, r.Targeted, r.Misses)
	}
	net := s.NetSavedBytes()
	pct := netPercent(net, s.RawBytes)
	fmt.Fprintf(&b, "%s\n", gt.Field("Net saved", gt.Number.Render(signedBytes(net))))
	label, tokens := "Saved tokens", humanTokens(approxTokens(net))
	if net < 0 {
		label, tokens = "Token overhead", humanTokens(approxTokens(-net))
	}
	fmt.Fprintf(&b, "%s\n", gt.Field(label, gt.Number.Render(tokens)))
	if s.RawBytes > 0 {
		fmt.Fprintf(&b, "%s %s\n", gt.Field("Efficiency", gt.bar(pct, 28)), gt.percent(pct))
	}
	if len(s.ByAgent) > 0 {
		fmt.Fprintf(&b, "\n%s\n", gt.Section.Render("Per Agent"))
		rows := make([][]string, 0, len(s.ByAgent))
		hasUnattributed := false
		for _, st := range s.ByAgent {
			label := st.Agent
			if label == "" {
				label = "(unattributed)"
				hasUnattributed = true
			}
			rate := "-"
			if st.RawBytes > 0 {
				rate = gt.percentBare(netPercent(st.NetSavedBytes(), st.RawBytes))
			}
			rows = append(rows, []string{label, fmt.Sprint(st.Commands),
				signedBytes(st.NetSavedBytes()), rate,
				weekEfficiency(st.Activity.Prior), weekEfficiency(st.Activity.Week)})
		}
		b.WriteString(gt.agentTable(rows))
		b.WriteByte('\n')
		var adjustments []string
		for _, st := range s.ByAgent {
			if n := st.Activity.Week.Adaptive; n > 0 {
				adjustments = append(adjustments, fmt.Sprintf("%s %d", st.Agent, n))
			}
		}
		if len(adjustments) > 0 {
			fmt.Fprintf(&b, "Kept more context after repeated fetches (last 7d) · %s\n", strings.Join(adjustments, ", "))
		}
		if hasUnattributed {
			fmt.Fprintf(&b, "%s\n", gt.Dim.Render("Unattributed commands ran without a detectable agent."))
		}
	}
	if len(s.ByProgram) > 0 {
		fmt.Fprintf(&b, "\n%s\n", gt.Section.Render("By Program (gross)"))
		maxSaved := maxProgramSaved(s.ByProgram)
		limit := min(len(s.ByProgram), 10)
		rows := make([][]string, 0, limit)
		for i := 0; i < limit; i++ {
			st := s.ByProgram[i]
			pct := programSavingsPct(st)
			rows = append(rows, []string{
				fmt.Sprintf("%d.", i+1),
				st.Program,
				fmt.Sprintf("%d", st.Count),
				ui.HumanBytes(st.SavedBytes),
				gt.percentBare(pct),
				gt.impact(st.SavedBytes, maxSaved, 18),
			})
		}
		b.WriteString(gt.table(rows))
		b.WriteByte('\n')
		if len(s.ByProgram) > limit {
			fmt.Fprintf(&b, "%s\n", gt.Dim.Render(fmt.Sprintf("... %d more programs", len(s.ByProgram)-limit)))
		}
	}
	if len(s.BySource) > 0 {
		fmt.Fprintf(&b, "\n%s\n", gt.Section.Render("By Source (gross)"))
		var maxSaved int64
		for _, st := range s.BySource {
			if st.SavedBytes > maxSaved {
				maxSaved = st.SavedBytes
			}
		}
		rows := make([][]string, 0, len(s.BySource))
		for _, st := range s.BySource {
			label := st.Source
			if label == "" {
				label = "(unattributed)"
			}
			rows = append(rows, []string{
				label,
				fmt.Sprintf("%d", st.Commands),
				ui.HumanBytes(st.SavedBytes),
				gt.percentBare(st.SavingsPct()),
				gt.impact(st.SavedBytes, maxSaved, 18),
			})
		}
		b.WriteString(gt.sourceTable(rows))
		b.WriteByte('\n')
		fmt.Fprintf(&b, "%s\n", gt.Dim.Render("hook = agent hook or plugin, shim = PATH shim, run = manual, mcp = MCP relay"))
	}
	return b.String()
}

func signedBytes(n int64) string {
	if n < 0 {
		return "-" + ui.HumanBytes(-n)
	}
	return ui.HumanBytes(n)
}

func weekEfficiency(w Window) string {
	if w.RawBytes == 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", netPercent(w.NetBytes, w.RawBytes))
}

func programSavingsPct(st CommandStat) float64 {
	if st.RawBytes == 0 {
		return 0
	}
	return float64(st.SavedBytes) / float64(st.RawBytes) * 100
}

func maxProgramSaved(stats []CommandStat) int64 {
	var max int64
	for _, st := range stats {
		if st.SavedBytes > max {
			max = st.SavedBytes
		}
	}
	return max
}

type gainTheme struct {
	ui.Theme
}

func (t gainTheme) percent(v float64) string {
	s := fmt.Sprintf("(%.1f%%)", v)
	switch {
	case v >= 70:
		return t.Good.Render(s)
	case v >= 30:
		return t.Warn.Render(s)
	case v < 0:
		return t.Bad.Render(s)
	default:
		return t.Dim.Render(s)
	}
}

func (t gainTheme) percentBare(v float64) string {
	s := fmt.Sprintf("%.1f%%", v)
	switch {
	case v >= 70:
		return t.Good.Render(s)
	case v >= 30:
		return t.Warn.Render(s)
	case v < 0:
		return t.Bad.Render(s)
	default:
		return t.Dim.Render(s)
	}
}

// bar/filledBar/emptyBar delegate to the embedded ui.Theme so every CLI bar
// shares one fill implementation (ui.Theme.Meter).
func (t gainTheme) bar(pct float64, width int) string { return t.Bar(pct, width) }

func (t gainTheme) filledBar(width int) string { return t.Meter(width, 0) }

func (t gainTheme) emptyBar(width int) string { return t.Meter(0, width) }

// impact renders the relative-impact bar for a table's last column, using the
// same unbracketed fill as the efficiency and session-adoption bars.
//
// The fill is sqrt-scaled (perceptual), not linear: one program routinely
// dwarfs the rest (e.g. rg saving 1.1 GB while #2 saves 21 MB), and a linear
// bar collapses every runner-up to zero cells, so the column only conveys
// information for the top row. sqrt keeps the outlier clearly dominant while
// giving the smaller-but-real contributors a legible bar. The exact bytes stay
// in the Saved column, so the bar can be perceptual without hiding the truth.
func (t gainTheme) impact(saved, maxSaved int64, width int) string {
	var inner string
	switch {
	case saved < 0:
		negative := min(width, 3)
		inner = t.Bad.Render(strings.Repeat("░", negative)) + t.emptyBar(max(width-negative, 0))
	case maxSaved <= 0 || saved == 0:
		inner = t.emptyBar(width)
	default:
		frac := math.Sqrt(float64(saved) / float64(maxSaved))
		filled := int(frac*float64(width) + 0.5)
		if filled > width {
			filled = width
		}
		// Floor any real saving at one tick so a program that genuinely cut
		// bytes never reads as "did nothing" next to an extreme outlier.
		if filled < 1 {
			filled = 1
		}
		if !t.Color {
			inner = strings.Repeat("#", filled) + strings.Repeat(".", width-filled)
		} else {
			inner = t.filledBar(filled) + t.emptyBar(width-filled)
		}
	}
	return inner
}

func (t gainTheme) table(rows [][]string) string {
	return t.tableWith([]string{"#", "Program", "Count", "Saved", "Avg%", "Impact"},
		map[int]bool{0: true, 2: true, 3: true, 4: true}, rows)
}

// sourceTable renders the by-source breakdown (Source/Count/Saved/Avg%/Impact),
// right-aligning the numeric columns (count, saved, avg%).
func (t gainTheme) sourceTable(rows [][]string) string {
	return t.tableWith([]string{"Source", "Count", "Saved", "Avg%", "Impact"},
		map[int]bool{1: true, 2: true, 3: true}, rows)
}

// agentTable shows net savings and compares adjacent rolling weeks.
func (t gainTheme) agentTable(rows [][]string) string {
	return t.tableWith([]string{"Agent", "Commands", "Net saved", "Net %", "Prev 7d", "Last 7d"},
		map[int]bool{1: true, 2: true, 3: true, 4: true, 5: true}, rows)
}

func (t gainTheme) tableWith(headers []string, rightAlign map[int]bool, rows [][]string) string {
	headerStyle := t.Header
	cellStyle := t.Cell
	borderStyle := t.Border
	return table.New().
		Border(lipgloss.NormalBorder()).
		BorderLeft(false).
		BorderRight(false).
		BorderStyle(borderStyle).
		Headers(headers...).
		Rows(rows...).
		StyleFunc(func(row, col int) lipgloss.Style {
			style := cellStyle
			if row == table.HeaderRow {
				style = headerStyle
			}
			if rightAlign[col] {
				return style.Align(lipgloss.Right).Padding(0, 1)
			}
			return style.Padding(0, 1)
		}).
		String()
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func approxTokens(bytes int64) int64 {
	if bytes <= 0 {
		return 0
	}
	return (bytes + 3) / 4
}

func humanTokens(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("~%d", n)
	}
	if n < 1_000_000 {
		return fmt.Sprintf("~%.1fK", float64(n)/1000)
	}
	return fmt.Sprintf("~%.1fM", float64(n)/1_000_000)
}
