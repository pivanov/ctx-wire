package main

import (
	"fmt"
	"strings"
	"time"

	"ctx-wire/internal/gain"
	"ctx-wire/internal/install"
)

// Report installation separately from observed use. Seeing a settings file
// cannot establish trust. Manual runs and MCP traffic do not prove a shell
// hook fired. Combine profiles without assigning traffic to a specific one.
func integrationHealth(s *gain.Summary, selected string) []gain.Integration {
	states := install.AgentHooks()
	var out []gain.Integration
	for _, name := range []string{"codex", "claude"} {
		if selected != "" && selected != name {
			continue
		}
		var last string
		for _, a := range s.ByAgent {
			if a.Agent == name {
				last = a.Activity.LastHook
			}
		}
		counts := map[string]int{}
		for _, h := range states {
			if h.Agent != name || !h.Managed {
				continue
			}
			switch {
			case h.Invalid:
				counts["unreadable"]++
			case !h.Shell:
				counts["missing shell hook"]++
			case h.Disabled:
				counts["disabled"]++
			case h.Outdated:
				counts["outdated"]++
			case !h.Secondary:
				counts["shell only"]++
			default:
				counts["configured"]++
			}
		}
		var parts []string
		for _, status := range []string{"configured", "shell only", "disabled", "missing shell hook", "outdated", "unreadable"} {
			if n := counts[status]; n > 0 {
				if n > 1 || len(counts) > 1 {
					status = fmt.Sprintf("%d %s", n, status)
				}
				parts = append(parts, status)
			}
		}
		if len(parts) == 0 {
			if last == "" && selected == "" {
				continue
			}
			parts = []string{"no managed shell hook found"}
		}
		traffic := "no hook activity in this history"
		if ts, err := time.Parse(time.RFC3339, last); err == nil {
			traffic = "last hook record " + ts.Local().Format("2006-01-02 15:04")
		}
		if !gain.Enabled() {
			traffic = "gain logging disabled"
		} else if last == "" && selected == "" && name == "codex" && counts["configured"] > 0 {
			traffic += " · review /hooks"
		}
		out = append(out, gain.Integration{Agent: name, Configuration: strings.Join(parts, ", "), Traffic: traffic})
	}
	return out
}
