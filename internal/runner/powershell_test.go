package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// stubPowerShell makes the fallback think it runs on Windows, with lookPath
// answering for the PowerShell hosts and every other name.
func stubPowerShell(t *testing.T, goos string, lookPath func(string) (string, error)) {
	t.Helper()
	oldGOOS, oldLook := runtimeGOOS, powerShellLookPath
	runtimeGOOS, powerShellLookPath = goos, lookPath
	t.Cleanup(func() { runtimeGOOS, powerShellLookPath = oldGOOS, oldLook })
}

// captureStderr is captureStdout for os.Stderr.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	done := make(chan string, 1)
	go func() {
		var b strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := r.Read(buf)
			b.Write(buf[:n])
			if err != nil {
				break
			}
		}
		done <- b.String()
	}()
	fn()
	_ = w.Close()
	os.Stderr = old
	return <-done
}

func TestPowerShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"":                 "''",
		"src/app.ts":       "'src/app.ts'",
		"it's":             "'it''s'",
		"a\u2019b":         "'a\u2019\u2019b'",
		"$env:SECRET":      "'$env:SECRET'",
		"x; Remove-Item y": "'x; Remove-Item y'",
		"файл.txt":         "'файл.txt'",
	} {
		if got := powerShellQuote(in); got != want {
			t.Errorf("powerShellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPowerShellScriptKeepsParametersBare(t *testing.T) {
	got := powerShellScript("Get-Content", []string{"-Path", "my file.txt", "-TotalCount", "5", "-5", "-Path:x"})
	want := "& 'Get-Content' -Path 'my file.txt' -TotalCount '5' '-5' '-Path:x'\n"
	if !strings.HasSuffix(got, want) {
		t.Errorf("script tail = %q, want suffix %q", got, want)
	}
	if !strings.Contains(got, "exit 127") {
		t.Error("script must keep the 127 status for a name PowerShell does not know either")
	}
}

func TestPowerShellFallbackGate(t *testing.T) {
	missing := errors.New("not found")
	look := func(found ...string) func(string) (string, error) {
		return func(name string) (string, error) {
			for _, f := range found {
				if name == f {
					return `C:\bin\` + name, nil
				}
			}
			return "", missing
		}
	}
	tests := []struct {
		name     string
		goos     string
		found    []string
		cmd      string
		wantOK   bool
		wantHost string
	}{
		{"not windows", "linux", []string{"pwsh.exe"}, "Get-Content", false, ""},
		{"real executable runs as is", "windows", []string{"git", "pwsh.exe"}, "git", false, ""},
		{"cmdlet prefers pwsh", "windows", []string{"pwsh.exe", "powershell.exe"}, "Get-Content", true, `C:\bin\pwsh.exe`},
		{"cmdlet falls back to Windows PowerShell", "windows", []string{"powershell.exe"}, "Get-Content", true, `C:\bin\powershell.exe`},
		{"no PowerShell at all keeps the 127", "windows", nil, "Get-Content", false, ""},
		{"empty name", "windows", []string{"pwsh.exe"}, "", false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stubPowerShell(t, tt.goos, look(tt.found...))
			exe, args, ok := powerShellFallback(tt.cmd, []string{"a.txt"})
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if !ok {
				return
			}
			if exe != tt.wantHost {
				t.Errorf("host = %q, want %q", exe, tt.wantHost)
			}
			want := []string{"-NoProfile", "-NonInteractive", "-OutputFormat", "Text", "-Command"}
			if len(args) != len(want)+1 || strings.Join(args[:len(want)], " ") != strings.Join(want, " ") {
				t.Fatalf("args = %q", args)
			}
			if script := args[len(want)]; !strings.Contains(script, "& 'Get-Content' 'a.txt'") {
				t.Errorf("decoded script = %q", script)
			}
		})
	}
}

func TestChildStdinNullOnlyForFallback(t *testing.T) {
	if childStdin(context.Background()) != os.Stdin {
		t.Error("a normal child must inherit os.Stdin")
	}
	if childStdin(withNullStdin(context.Background())) != nil {
		t.Error("the PowerShell fallback must get a null stdin")
	}
}

// TestRunPowerShellFallbackEndToEnd drives a real PowerShell through Run with
// the Windows branch forced on, the way `ctx-wire run Get-Content <file>`
// arrives from an agent on Windows. It runs once per host found: pwsh on any OS
// that has it, and Windows PowerShell 5.1 on Windows (the CI windows job).
func TestRunPowerShellFallbackEndToEnd(t *testing.T) {
	ran := false
	for _, host := range []struct{ exe, stubbed string }{
		{"pwsh", "pwsh.exe"},
		{"powershell", "powershell.exe"},
	} {
		path, err := exec.LookPath(host.exe)
		if err != nil {
			continue
		}
		ran = true
		t.Run(host.exe, func(t *testing.T) {
			stubPowerShell(t, "windows", func(name string) (string, error) {
				switch name {
				case host.stubbed:
					return path, nil
				case "pwsh.exe", "powershell.exe":
					return "", exec.ErrNotFound
				}
				return exec.LookPath(name)
			})
			checkPowerShellFallback(t)
		})
	}
	if !ran {
		t.Skip("no PowerShell installed")
	}
}

func checkPowerShellFallback(t *testing.T) {
	t.Setenv("CTX_WIRE_TEE_DIR", t.TempDir())
	reg := mustRegistry(t)

	// A name with a quote and a dollar sign, and non-ASCII content, so quoting
	// and the UTF-8 output encoding are both exercised. The BOM lets Windows
	// PowerShell 5.1, which reads a BOM-less file as ANSI, see UTF-8 too.
	file := filepath.Join(t.TempDir(), "it's $HOME.txt")
	if err := os.WriteFile(file, []byte("\uFEFFпърви ред\nsecond\nthird\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// An open stdin pipe that is never closed: the fallback must not wait on it.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	oldStdin := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = oldStdin })

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	var code int
	out := captureStdout(t, func() {
		code, err = Run(ctx, reg, "Get-Content", []string{"-Path", file, "-TotalCount", "2"})
	})
	if err != nil || code != 0 {
		t.Fatalf("Run = %d, %v; output %q", code, err, out)
	}
	if want := "първи ред\nsecond\n"; strings.ReplaceAll(out, "\r\n", "\n") != want {
		t.Errorf("output = %q, want %q", out, want)
	}

	// A cmdlet error must reach the agent as plain text: no "#< CLIXML" envelope
	// (what -EncodedCommand produces without -OutputFormat Text) and no ANSI.
	errOut := captureStderr(t, func() {
		code, _ = Run(ctx, reg, "Get-Content", []string{filepath.Join(t.TempDir(), "missing.txt")})
	})
	if code != 1 {
		t.Errorf("cmdlet error exit = %d, want 1", code)
	}
	if !strings.Contains(errOut, "Cannot find path") || strings.Contains(errOut, "CLIXML") || strings.Contains(errOut, "\x1b[") {
		t.Errorf("cmdlet error stderr = %q, want plain text", errOut)
	}

	errOut = captureStderr(t, func() {
		code, _ = Run(ctx, reg, "ctx-wire-no-such-cmdlet", nil)
	})
	if code != 127 || !strings.Contains(errOut, `"ctx-wire-no-such-cmdlet" is not an executable`) {
		t.Errorf("unknown name = %d, %q; want 127 and a clear message", code, errOut)
	}

	// Awkward values must survive the Windows command line and PowerShell
	// parsing unchanged: double quotes, a trailing backslash, things that would
	// expand in PowerShell or cmd.exe, a quote, runs of spaces.
	tricky := []string{`say "hi"`, `C:\dir\`, `$env:PATH`, `%PATH%`, `it's`, `two  spaces`}
	out = captureStdout(t, func() {
		code, err = Run(ctx, reg, "Write-Output", tricky)
	})
	if err != nil || code != 0 {
		t.Fatalf("Write-Output = %d, %v", code, err)
	}
	if got, want := strings.ReplaceAll(out, "\r\n", "\n"), strings.Join(tricky, "\n")+"\n"; got != want {
		t.Errorf("Write-Output round trip = %q, want %q", got, want)
	}

	got, code, err := Capture(ctx, reg, "Get-Content", []string{file})
	if err != nil || code != 0 || !strings.Contains(got, "third") {
		t.Errorf("Capture = %q, %d, %v", got, code, err)
	}
}
