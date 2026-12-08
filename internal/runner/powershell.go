package runner

import (
	"context"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
)

// On Windows an agent told to "prefer ctx-wire run" types PowerShell commands
// through it: `ctx-wire run Get-Content src/app.ts`. Get-Content is a cmdlet,
// not a program, so exec found nothing and the agent got "command not found"
// for a read that works without ctx-wire (reported 2026-12-08 from a Windows
// team). The same holds for functions, aliases and .ps1 scripts.
//
// So when a name does not resolve to an executable on Windows, run it through
// PowerShell instead of failing. This only ever replaces what would have been a
// 127, so it cannot change a command that works today. The output still goes
// through the normal pipeline (scrub, ceiling, spool, gain), recorded under the
// name the agent typed.

// runtimeGOOS and powerShellLookPath are vars so tests can drive the Windows
// branch (and a real pwsh, where one is installed) from any OS.
var (
	runtimeGOOS        = runtime.GOOS
	powerShellLookPath = exec.LookPath
)

// powerShellHosts are tried in order: PowerShell 7 first (UTF-8 by default),
// then Windows PowerShell 5.1, which every supported Windows ships.
var powerShellHosts = []string{"pwsh.exe", "powershell.exe"}

// powerShellFallback returns the PowerShell executable and arguments that run
// name+args as a PowerShell command, or ok=false to exec name as usual.
func powerShellFallback(name string, args []string) (exe string, psArgs []string, ok bool) {
	if runtimeGOOS != "windows" || name == "" {
		return "", nil, false
	}
	if _, err := powerShellLookPath(name); err == nil {
		return "", nil, false
	}
	for _, host := range powerShellHosts {
		if p, err := powerShellLookPath(host); err == nil {
			exe = p
			break
		}
	}
	if exe == "" {
		return "", nil, false
	}
	// Plain -Command, not -EncodedCommand: with -EncodedCommand, Windows
	// PowerShell 5.1 writes the error stream as "#< CLIXML" XML whatever
	// -OutputFormat says (caught by the windows CI job; pwsh 7 honors the flag).
	// The script is one argument, which os/exec quotes with the standard Windows
	// rules and both hosts (.NET programs) parse back exactly. -Command must be
	// last: everything after it is the script.
	return exe, []string{
		"-NoProfile", "-NonInteractive", "-OutputFormat", "Text",
		"-Command", powerShellScript(name, args),
	}, true
}

// powerShellScript builds the script that runs name+args. Every value is a
// single-quoted literal, so nothing in it expands ($env:X stays text). Only a
// token shaped like a parameter name (-Path, -TotalCount) stays bare, or the
// cmdlet would receive it as a positional string.
func powerShellScript(name string, args []string) string {
	var b strings.Builder
	// No progress records (Windows PowerShell writes them as CLIXML noise when
	// stderr is redirected), UTF-8 to our pipe instead of the OEM code page (which
	// mangles Cyrillic and other non-ASCII text), and no ANSI color in errors
	// (PowerShell 7.2+; $PSStyle is $null on 5.1).
	b.WriteString("$ProgressPreference = 'SilentlyContinue'\n")
	b.WriteString("[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)\n")
	b.WriteString("if ($PSStyle) { $PSStyle.OutputRendering = 'PlainText' }\n")
	// Keep the shell's "command not found" status when PowerShell does not know
	// the name either, so callers can still tell "not installed" from "failed".
	b.WriteString("if (-not (Get-Command -Name " + powerShellQuote(name) + " -ErrorAction SilentlyContinue)) {\n")
	b.WriteString("  [Console]::Error.WriteLine(" + powerShellQuote("ctx-wire: \""+name+"\" is not an executable, cmdlet, function, alias or script") + ")\n")
	b.WriteString("  exit 127\n")
	b.WriteString("}\n")
	b.WriteString("& " + powerShellQuote(name))
	for _, a := range args {
		b.WriteByte(' ')
		if powerShellParamName.MatchString(a) {
			b.WriteString(a)
		} else {
			b.WriteString(powerShellQuote(a))
		}
	}
	b.WriteByte('\n')
	return b.String()
}

// powerShellParamName matches a bare parameter token: -Path, -TotalCount, -Recurse.
var powerShellParamName = regexp.MustCompile(`^-[A-Za-z_][A-Za-z0-9_]*$`)

// powerShellQuote returns s as a single-quoted PowerShell string. PowerShell
// also treats the typographic single quotes as quote characters, so those are
// doubled too.
func powerShellQuote(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		switch r {
		case '\'', '‘', '’', '‚', '‛':
			b.WriteRune(r)
		}
		b.WriteRune(r)
	}
	b.WriteByte('\'')
	return b.String()
}

// nullStdinKey marks a context whose child must get an empty stdin. Windows
// PowerShell 5.1 waits for EOF on a redirected stdin before it exits, so an
// agent shell that keeps its stdin pipe open would hang the fallback forever.
// No cmdlet reached this way reads ctx-wire's stdin anyway.
type nullStdinKey struct{}

func withNullStdin(ctx context.Context) context.Context {
	return context.WithValue(ctx, nullStdinKey{}, true)
}

// childStdin is the stdin a child started under ctx inherits.
func childStdin(ctx context.Context) io.Reader {
	if v, _ := ctx.Value(nullStdinKey{}).(bool); v {
		return nil // os/exec connects nil to the null device
	}
	return os.Stdin
}
