// Package runner executes a command, filters its output through the matching
// filter, and propagates the exit code. It is the core token-saving path:
// verbose output is compressed, secrets are scrubbed before anything is printed
// or persisted, and on failure the full (scrubbed) output is teed to disk.
//
// Commands that need a live terminal or stream indefinitely (editors, pagers,
// REPLs, `-f`/`--follow`, `--watch`) bypass capture and run with inherited
// stdio so they are never broken to save tokens.
package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"ctx-wire/internal/agent"
	"ctx-wire/internal/commandpolicy"
	"ctx-wire/internal/filter"
	"ctx-wire/internal/gain"
	"ctx-wire/internal/recent"
	"ctx-wire/internal/scrub"
	"ctx-wire/internal/shim"
	"ctx-wire/internal/stripstack"
	"ctx-wire/internal/tee"
	"ctx-wire/internal/telemetry"
)

// maxCapture bounds the bytes retained in memory per stream so a runaway
// command cannot exhaust memory. Output beyond the cap is dropped from the
// in-memory result and flagged as truncated; the full output is still spooled
// to disk. It is a var so tests can shrink it. The on-disk spool is unaffected.
var maxCapture = 10 << 20 // 10 MiB

// WaitDelay bounds how long Wait blocks on the command's I/O pipes after the
// process itself exits, so a descendant that inherited stdout cannot hold
// ctx-wire open indefinitely. A var (not const) so tests can shrink it and
// exercise the descendant-holds-stdout path without costing real seconds.
// Consumed by the Unix command builder; the Windows one does not set it.
var WaitDelay = 3 * time.Second

// incompleteIONote reports exactly what a WaitDelay expiry cost, and nothing
// more. What ErrWaitDelay actually proves is narrow: an output pipe was still
// open when the grace period elapsed, so Go force-closed it. It does not
// identify what held the pipe. A descendant that inherited stdout is the usual
// cause, but os/exec also copies through goroutines for non-file writers, so the
// note names the pipe rather than blaming a background process. Nor can it
// promise that everything written before the close survived: if the copier
// itself stalls, pipe data written before closure is dropped unread. So the note
// claims only what is certain, that whatever was not copied before the close is
// gone. A vaguer "output may be incomplete" would fire on every
// `docker compose up -d`, cast doubt on output that is nearly always whole, and
// invite a fetch that returns identical bytes, inflating the very redemption
// counters the retrieval-feedback work reads as an over-filtering signal.
const incompleteIONote = "[ctx-wire: an output pipe remained open past the grace period and was closed; any output not copied before closure was not captured]"

// syntheticRecoveryHintBytes is how much raw output a match_output/on_empty
// collapse must discard before the agent is pointed at the spool. Below it the
// spool is still retained, just silently: a two-line "npm: ok" collapse does not
// need a recovery pointer, whereas a collapsed multi-kilobyte response probably
// held something the agent wanted.
const syntheticRecoveryHintBytes = 4 << 10 // 4 KiB

// explicitRangeCeiling bounds how many lines an explicit, bounded read
// (sed -n 'A,Bp', head/tail -n N) may carry past the per-filter line cap. A
// deliberate slice up to this size honors the agent's own bound; beyond it the
// normal cap + spool applies, so a huge "explicit" range (sed -n '1,99999p')
// still cannot flood context.
const explicitRangeCeiling = 300

// EnvSource is set to "hook" by `ctx-wire run --agent ...` (how a rewrite hook or
// plugin invokes us), so gain can record the true entry point. Process-tree
// agent detection is not a reliable hook signal on its own.
const EnvSource = "CTX_WIRE_SOURCE"

// Run executes name+args, applies the matching filter from reg, scrubs all
// output to the process stdio, and returns the child's exit code. A non-nil
// error indicates ctx-wire itself failed to launch the command (distinct from
// the command exiting non-zero, which is reported via the returned code).
func Run(ctx context.Context, reg *filter.Registry, name string, args []string) (int, error) {
	// Resolve once, strictly: if name resolves only to a ctx-wire shim with no
	// real binary, fail cleanly with 127 instead of re-executing the shim (which
	// would bounce back into it). Covers both the bypass and filtered paths.
	execName, err := shim.ResolveRealStrict(name)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ctx-wire: %v\n", err)
		return 127, nil
	}
	// execArgs is what the child actually gets; name+args stay what the agent
	// typed (filter matching, bypass policy, scrubbed command, gain).
	execArgs := args
	if ps, psArgs, ok := powerShellFallback(name, args); ok {
		execName, execArgs = ps, psArgs
		ctx = withNullStdin(ctx)
	}
	// Record that a shim wired into us up front, before the bypass/filter branch,
	// so the usage signal counts EVERY shim invocation. Bypassed commands return
	// early below and would otherwise never be recorded, which would let a real
	// steering user read zero recorded shim use (and mislead the auto-prune).
	if shimName := os.Getenv(shim.EnvName); shimName != "" {
		_ = shim.RecordUse(shimName, scrub.Command(name, args))
	}
	if shouldBypass(name, args) {
		return runInherited(ctx, execName, execArgs)
	}
	cmdline := commandLine(name, args)
	scrubbedCmd := scrub.Command(name, args)
	spool := tee.NewSpool(scrubbedCmd)

	// A configured full-context file (skill / instruction doc) must reach the
	// agent whole: stream it scrubbed but skip both the filter cap and the
	// passthrough ceiling. Scrubbing is preserved (streamLive still wraps
	// scrub.NewWriter); only capping is bypassed.
	if commandpolicy.IsFullFileRead(name, args) {
		return streamLive(ctx, execName, execArgs, scrubbedCmd, spool, os.Stdout, os.Stderr, true)
	}

	// Machine-readable output (git --porcelain/-z/--format) is consumed by a
	// parser, an IDE's Source Control panel or a script, not the agent. A line
	// filter or dedup would corrupt it (VS Code polling `git status --porcelain -z`
	// through a PATH shim and seeing a truncated file list), so stream it whole and
	// unfiltered (scrubbing preserved). The byte ceiling is a flood backstop: keep
	// it for agent callers (hook/MCP; the full output is still spooled and
	// recoverable via `ctx-wire fetch`) and lift it only for an external tool
	// reaching us through a PATH shim, which must parse the whole output and where
	// a cap buys the agent nothing.
	if commandpolicy.IsMachineReadable(name, args) {
		ceilingOff := os.Getenv(shim.EnvName) != ""
		return streamLive(ctx, execName, execArgs, scrubbedCmd, spool, os.Stdout, os.Stderr, ceilingOff)
	}

	// `ctx-wire run sh -lc '<a && b; c>'` (agents type this form themselves, so
	// no hook ever looks inside it): run the same shell with each segment of the
	// script wrapped, so every inner command gets its own filter. The inner runs
	// record their own gain; this outer run keeps only the ceiling as a backstop
	// and records nothing, or its bytes would be counted twice.
	if split, ok := shellSplitArgs(name, args); ok {
		return streamLiveMode(ctx, execName, split, scrubbedCmd, spool, os.Stdout, os.Stderr, false, "")
	}

	matched := reg.Find(cmdline)

	// No filter: stream output live (line-buffered, scrubbed) so long-running
	// commands surface progress instead of buffering until exit.
	if matched == nil {
		return streamLive(ctx, execName, execArgs, scrubbedCmd, spool, os.Stdout, os.Stderr, false)
	}

	// A filter needs the whole output, so buffer (bounded), then emit.
	out, errOut, hint, code, err := runBuffered(ctx, reg, matched, execName, execArgs, cmdline, scrubbedCmd, spool)
	if err != nil {
		return code, err
	}
	if out != "" {
		fmt.Fprint(os.Stdout, out)
	}
	if errOut != "" {
		fmt.Fprint(os.Stderr, errOut)
	}
	if hint != "" {
		fmt.Fprintln(os.Stderr, hint)
	}
	return code, nil
}

func commandLine(name string, args []string) string {
	return strings.TrimSpace(name + " " + strings.Join(args, " "))
}

// streamLive runs the command and streams its output live to the given writers,
// scrubbing in-flight (line-buffered, with multi-line secrets held back). The
// full scrubbed output is spooled to disk and kept if the command fails. Used
// for the passthrough path, where there is no filter that needs whole output.
func streamLive(ctx context.Context, name string, args []string, scrubbedCmd string, spool *tee.Spool, stdout, stderr io.Writer, ceilingOff bool) (int, error) {
	return streamLiveMode(ctx, name, args, scrubbedCmd, spool, stdout, stderr, ceilingOff, "passthrough")
}

// streamLiveMode is streamLive with the gain mode to record; an empty mode
// records nothing (a split shell script whose inner runs record themselves).
func streamLiveMode(ctx context.Context, name string, args []string, scrubbedCmd string, spool *tee.Spool, stdout, stderr io.Writer, ceilingOff bool, gainMode string) (int, error) {
	emitOut := &countWriter{w: stdout}
	emitErr := &countWriter{w: stderr}
	// The passthrough ceiling sits between the scrubber and the agent: the head
	// streams live, each stream's tail is kept, and the middle of an oversized
	// dump is omitted with a marker. The spool branch below is NOT limited, so
	// the full scrubbed output stays recoverable whenever the ceiling fires.
	var outLim, errLim *ceilWriter
	outDst, errDst := io.Writer(emitOut), io.Writer(emitErr)
	if head, tail, enabled := passthroughCeiling(); enabled && !ceilingOff {
		ceil := newStreamCeiling(head, tail)
		outLim, errLim = ceil.writer(emitOut), ceil.writer(emitErr)
		outDst, errDst = outLim, errLim
	}
	outScrub := scrub.NewWriter(outDst)
	errScrub := scrub.NewWriter(errDst)
	rawOut := &counter{}
	rawErr := &counter{}

	code, incompleteIO, err := execChild(ctx, name, args,
		io.MultiWriter(outScrub, spool, rawOut),
		io.MultiWriter(errScrub, spool, rawErr))

	// Flush held-back bytes regardless of outcome.
	_ = outScrub.Close()
	_ = errScrub.Close()
	truncated := false
	if outLim != nil {
		ot, outErr := outLim.flush()
		et, errErr := errLim.flush()
		truncated = ot || et
		if outErr != nil || errErr != nil {
			// A broken stdout/stderr pipe loses the tail from the live stream, but the
			// full scrubbed output is in the spool and the fetch hint below goes to
			// stderr. Surface the failure instead of swallowing it.
			fmt.Fprintf(emitErr, "ctx-wire: ceiling flush write failed: out=%v err=%v\n", outErr, errErr)
		}
	}

	if err != nil {
		_, _ = spool.Finalize(false)
		return code, err
	}
	if incompleteIO {
		fmt.Fprintln(emitErr, incompleteIONote)
	}
	// Keep the spool on failure or truncation, but only POINT at it when the
	// ceiling actually omitted bytes. Passthrough already streamed the full scrubbed
	// output live, so on a plain failure with nothing omitted the agent already has
	// everything and a "[full output: ...]" footer would be pure net-negative cost.
	// An incomplete-IO run also retains the spool, as a forensic copy of whatever
	// WAS captured. Retention is silent: no hint is printed, so no hash is
	// surfaced and the file is kept for post-hoc inspection rather than being
	// directly agent-recoverable. That is deliberate, since hinting here would let
	// any backgrounded descendant inflate the fetch-redemption counters that the
	// retrieval-feedback work reads as an over-filtering signal.
	e := gainEntry(scrubbedCmd, code)
	if path, ok := spool.FinalizeFor(code != 0 || truncated || incompleteIO, e.Agent); ok && truncated {
		fmt.Fprintln(emitErr, tee.Hint(path))
		_, e.Offer = tee.Origin(path)
	}
	if gainMode != "" {
		e.Mode = gainMode
		e.RawBytes, e.EmittedBytes = rawOut.n+rawErr.n, emitOut.n+emitErr.n
		recordGain(e)
	}
	return code, nil
}

// runBuffered runs the command capturing output into bounded buffers, applies
// the matching filter (if any), scrubs the result, and spools the full scrubbed
// output to disk (kept on failure or truncation). It returns the strings to
// deliver rather than writing them, so both the CLI and MCP paths can reuse it.
func runBuffered(ctx context.Context, reg *filter.Registry, matched *filter.CompiledFilter, name string, args []string, cmdline, scrubbedCmd string, spool *tee.Spool) (stdoutText, stderrText, hint string, code int, err error) {
	outCap := &capWriter{max: maxCapture}
	errCap := &capWriter{max: maxCapture}

	var incompleteIO bool
	code, incompleteIO, err = execChild(ctx, name, args,
		io.MultiWriter(outCap, spool),
		io.MultiWriter(errCap, spool))
	if err != nil {
		_, _ = spool.Finalize(false)
		return "", "", "", code, err
	}

	out := outCap.String()
	errOut := errCap.String()
	e := gainEntry(scrubbedCmd, code)

	filterName := ""
	mode := "passthrough"
	filterTruncated := false
	emptyTailFallback := false
	collapsedRawBytes := 0
	var headCut *filter.HeadCut
	filterChanged := false
	switch f := matched; {
	case f == nil:
		stdoutText = scrub.Scrub(out)
		stderrText = scrub.Scrub(errOut)
	default:
		filterName = f.Name
		mode = "filtered"
		text := out
		if f.FilterStderr {
			text = out + errOut
		}
		failed := code != 0
		opts := filter.ApplyOptions{
			SuppressSyntheticSuccess: failed,
			KeepTailOnTruncate:       failed,
			TruncateLevel:            filter.ResolveTruncateLevel(),
		}
		// An explicit, bounded line request (sed -n 'A,Bp', head/tail -n N) up to
		// the ceiling honors the agent's own bound instead of the filter's cap, so
		// a deliberate slice is not re-capped. Scrub and truncate_lines_at still apply.
		if span, ok := commandpolicy.ExplicitLineSpan(name, args); ok && span <= explicitRangeCeiling {
			opts.MaxLinesOverride = &span
		}
		applied := applySafe(f, text, opts)
		// Only reapply a filter that would actually cut this response. Explicit
		// slices, user filters, shims and the independent byte ceiling stay fixed.
		if applied.Truncated && f.Builtin && opts.MaxLinesOverride == nil && filter.AutomaticLevel() &&
			e.Source != "shim" && !stdoutIsFile() && gain.MoreContext(e.Agent, f.Name) {
			opts.TruncateLevel = filter.LevelLight
			applied = applySafe(f, text, opts)
			e.Adaptive = true
		}
		// Rejoining lines drops a trailing newline; that is not a change.
		filterChanged = applied.Truncated || strings.TrimRight(applied.Output, "\n") != strings.TrimRight(text, "\n")
		// The structured-output guard is evaluated against the RAW output, before
		// the filter's result is consulted, because a filter can destroy a complete
		// JSON document without ever setting Truncated. `match_output` is the sharp
		// case: kubectl.toml's unanchored alternation matched the word "created"
		// inside an ordinary annotation and replaced an entire successful ConfigMap
		// response with "kubectl: ok". Gating the guard on Truncated meant it never
		// ran for that path, and since nothing looked truncated the spool was
		// dropped too, so the payload was unrecoverable. strip/keep/replace can
		// invalidate a document the same way.
		if jsonText, jsonMode, ok := jsonGuard(out, filterAltered(text, applied), f.FilterStderr, f.ReducesJSON()); ok {
			mode = jsonMode
			stdoutText = jsonText
			stderrText = scrub.Scrub(errOut)
			filterTruncated = jsonMode == jsonModeCapped
		} else {
			// A synthetic message means the real output is gone and nothing in it is
			// derivable from what the agent receives. The JSON guard above covers the
			// structured case, but ~39 of the filters using match_output have at least
			// one unanchored pattern, so the same collapse can hit plain text in
			// filters nobody has audited. Keep the bytes recoverable there too.
			if applied.Synthetic && len(strings.TrimSpace(text)) > 0 {
				collapsedRawBytes = len(text)
			}
			filterTruncated = applied.Truncated
			stripped := maybeStripStack(applied.Output, &filterTruncated)
			// The remainder of a clean head cut is addressable in the spool only
			// when the spool is this stream alone and nothing else rewrote it.
			if applied.HeadCut != nil && stripped == applied.Output && !f.FilterStderr && errCap.total == 0 && !outCap.truncated {
				headCut = applied.HeadCut
			}
			stdoutText = withTrailingNewline(scrub.Scrub(stripped))
			if !f.FilterStderr {
				// Most language runtimes print stack traces to stderr, so strip it
				// too when the filter did not already merge it into stdout.
				stderrText = scrub.Scrub(maybeStripStack(errOut, &filterTruncated))
			}
			// Safety net: a command whose filter stripped every line would otherwise
			// reach the agent as empty output. Fall back to the tail of the raw
			// filtered input, but only when stderrText is also empty: for the common
			// stderr-on-failure tools the error is already visible there, so a raw
			// stdout tail would just re-add the noise the filter correctly removed.
			// stderrText is empty exactly when filter_stderr consumed the stream, the
			// error went to stdout, or the streams were merged with 2>&1.
			// Filters with on_empty are naturally exempt (they emit a non-empty
			// message, so stdoutText=="" is false). Legitimately-empty output (e.g.
			// grep no-match) is excluded by text != "" (raw was empty too).
			if strings.TrimSpace(stdoutText) == "" &&
				strings.TrimSpace(stderrText) == "" &&
				strings.TrimSpace(text) != "" {
				stdoutText = withTrailingNewline(scrub.Scrub(tailLines(text, emptyTailLines)))
				emptyTailFallback = true
			}
		}
	}

	// Output backstop: a filter bounds lines, not bytes, so a few huge lines (a
	// crash dump, a minified bundle, a one-line JSON blob) could still flood the
	// agent. Apply the passthrough ceiling to the final text, but only when that
	// cannot corrupt what a program reads: when the agent is known to be the
	// reader (a hook wraps only a pipeline's final stage, and MCP returns a tool
	// result), or when a filter already rewrote plain text. Output a filter left
	// untouched on purpose (go list -json, a whole JSON document) stays
	// byte-exact for a manual `ctx-wire run ... | jq`. Output redirected to a
	// file, and PATH-shim traffic (an IDE or script is the usual reader), are
	// never cut.
	if head, tail, ok := passthroughCeiling(); ok && !stdoutIsFile() && os.Getenv(shim.EnvName) == "" {
		src := os.Getenv(EnvSource)
		agentReader := src == "hook" || src == "mcp"
		if agentReader || (mode == "filtered" && filterChanged) {
			var cutOut, cutErr bool
			stdoutText, cutOut = ceilText(stdoutText, head, tail)
			stderrText, cutErr = ceilText(stderrText, head-min(len(stdoutText), head), tail)
			if cutOut || cutErr {
				filterTruncated = true
				headCut = nil
			}
		}
	}

	var rawStdout, rawStderr string
	complete := !outCap.truncated && !errCap.truncated && !incompleteIO
	if complete && filterTruncated && code == 0 && !emptyTailFallback && collapsedRawBytes == 0 &&
		mode == "filtered" && matched.Builtin && filter.AutomaticLevel() && e.Source != "shim" && !stdoutIsFile() {
		rawStdout, rawStderr = scrub.Scrub(out), scrub.Scrub(errOut)
		if cheapWholeOutput(matched, rawStdout, rawStderr, stdoutText, stderrText) {
			stdoutText, stderrText = rawStdout, rawStderr
			filterTruncated, headCut = false, nil
		}
	}
	truncated := outCap.truncated || errCap.truncated || filterTruncated
	// Truncation notices and the spool hint are diagnostic metadata, not command
	// output. They go on the hint channel (written to stderr by the CLI), so they
	// never contaminate stdout when ctx-wire run is a pipe producer or inside a
	// command substitution.
	var meta []string
	if outCap.truncated || errCap.truncated {
		meta = append(meta, fmt.Sprintf("[ctx-wire: in-memory output truncated at %d bytes per stream]", maxCapture))
	}
	if filterTruncated && headCut == nil {
		meta = append(meta, "[ctx-wire: filter output truncated]")
	}
	if emptyTailFallback {
		meta = append(meta, "[ctx-wire: filter emptied the output; showing raw tail]")
	}
	if incompleteIO {
		meta = append(meta, incompleteIONote)
	}

	// Spool retention + net-negative guard. The recovery footer earns its bytes
	// only when content was actually omitted. On a failure with no truncation, if
	// the filtered output plus the footer is not smaller than the full scrubbed
	// raw, the raw is complete and no larger, so emit it instead and drop the
	// footer and spool. Truncation and the empty-tail fallback always keep the
	// footer (genuine recovery). The fallback emits the already-scrubbed raw, never
	// unsanitized bytes.
	// An incomplete-IO run additionally retains the spool as a forensic copy of
	// the captured bytes, which matters most when a filter reduced them without
	// setting Truncated (match_output collapse, strip/keep). Retention is SILENT:
	// the footer logic below stays gated on the original failure/recovery
	// condition, so no pointer is emitted and no hash is surfaced. The file is
	// kept for post-hoc inspection, not as a directly agent-recoverable artifact,
	// so a backgrounded descendant cannot inflate the redemption counters the
	// retrieval-feedback work reads as an over-filtering signal.
	// A synthetic collapse always retains the spool, since the real output is not
	// derivable from the message the agent sees. Unlike the incomplete-IO case,
	// data genuinely was lost here, so a large collapse also earns a recovery
	// pointer; below the threshold it retains silently, keeping the redemption
	// counters meaningful for the retrieval-feedback work.
	recovery := truncated || emptyTailFallback || collapsedRawBytes >= syntheticRecoveryHintBytes
	keep := code != 0 || recovery || incompleteIO || collapsedRawBytes > 0
	if path, ok := spool.FinalizeFor(keep, e.Agent); ok && (code != 0 || recovery) {
		footer := tee.Hint(path)
		// The spool is scrubbed, and scrubbing can fold a multi-line secret into
		// one line, which shifts every later line number. Point at a range only
		// when the spool still has exactly the raw output's lines.
		if headCut != nil && tee.LineCount(path) == strings.Count(out, "\n") {
			footer = tee.RangeHint(path, headCut.Shown, headCut.Total)
		} else {
			headCut = nil
		}
		if rawStdout == "" && rawStderr == "" {
			rawStdout, rawStderr = scrub.Scrub(out), scrub.Scrub(errOut)
		}
		if mode == "filtered" && e.Source != "shim" && !stdoutIsFile() && complete {
			saving := len(rawStdout) + len(rawStderr) - len(stdoutText) - len(stderrText) - len(footer) - len(strings.Join(meta, "\n")) - 2
			if note := contextHint(matched, headCut, rawStdout, rawStderr, stdoutText+stderrText, code != 0, saving); note != "" {
				footer = note + "\n" + footer
			}
		}
		_, e.Offer = tee.Origin(path)
		switch {
		case recovery:
			// Genuine recovery (truncation / empty-tail): always show the pointer.
			meta = append(meta, footer)
		case len(stdoutText)+len(stderrText) >= len(rawStdout)+len(rawStderr):
			// The filter did not shrink the output, so the full scrubbed raw is no
			// larger and is complete: emit it (the agent already has everything) and
			// skip the pointer. Always scrubbed, never raw bytes.
			stdoutText, stderrText = rawStdout, rawStderr
			e.Offer = 0
		case len(stdoutText)+len(stderrText)+len(footer)+1 < len(rawStdout)+len(rawStderr):
			// The filter saved more than the footer costs: keep the recovery pointer.
			meta = append(meta, footer)
		default:
			e.Offer = 0
			// The filter helped, but by fewer bytes than the footer would add: keep
			// the smaller filtered output and drop the pointer so the footer can
			// never make a failure net-negative. The spool stays on disk as a
			// best-effort recovery copy.
		}
	} else if recovery {
		meta = append(meta, "[ctx-wire: full output unavailable]")
	}

	hint = strings.Join(meta, "\n")
	e.Filter, e.Mode = filterName, mode
	e.RawBytes = outCap.total + errCap.total
	e.EmittedBytes = len(stdoutText) + len(stderrText) + len(withTrailingNewline(hint))
	recordGain(e)
	recordRecent(scrubbedCmd, filterName, mode, outCap, errCap, stdoutText, stderrText+withTrailingNewline(hint), code)
	return stdoutText, stderrText, hint, code, nil
}

// emptyTailLines bounds how many trailing lines of raw output the empty-output
// fallback surfaces when a filter empties a command's output. The full scrubbed
// output is always spooled, so this only needs to be enough to show the error.
const emptyTailLines = 20

// tailLines returns the last n lines of s (a trailing newline is ignored).
func tailLines(s string, n int) string {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func gainEntry(cmdline string, code int) gain.Entry {
	e := gain.Entry{Command: cmdline, ExitCode: code, Source: gainSource()}
	if gain.Enabled() {
		e.Agent = agent.Current()
	}
	return e
}

// recordGain appends a gain entry, best-effort. Telemetry must never break a run.
func recordGain(e gain.Entry) {
	if !gain.Enabled() {
		return
	}
	if err := gain.RecordOutput(e); err == nil {
		_, _ = telemetry.RecordCommand(e.Command, e.Agent, e.RawBytes, e.EmittedBytes)
	}
}

// gainSource records how ctx-wire was reached, so hook-vs-shim savings can be
// compared (the benchmark for narrowing shim coverage). The shim sets
// CTX_WIRE_SHIM; the `run --agent` wrapper form (used by hooks/plugins, rarely
// by hand) sets EnvSource=hook. An attributed agent alone is NOT a hook signal:
// a bare `ctx-wire run` typed inside an agent session also resolves an agent via
// process-tree detection, so anything without those markers is a plain run.
func gainSource() string {
	switch {
	case os.Getenv(shim.EnvName) != "":
		return "shim"
	case os.Getenv(EnvSource) == "hook":
		return "hook"
	case os.Getenv(EnvSource) == "mcp":
		// The MCP server sets EnvSource=mcp so run_command savings are attributed
		// to the MCP reach-path instead of a generic "run".
		return "mcp"
	default:
		return "run"
	}
}

// retentionOpts configures the recent-outputs store; off until main wires it
// from config. Only the buffered (filtered) path records; streamed passthrough
// output is not in memory to retain.
var retentionOpts recent.Options

// SetRetention configures the recent-outputs store used by `ctx-wire inspect`.
// Disabled by default.
func SetRetention(o recent.Options) { retentionOpts = o }

// recordRecent stores the just-emitted command output, best-effort. No-op when
// retention is off. The raw (pre-filter) body is scrubbed and stored only when
// the raw tier is enabled; the emitted text is already scrubbed.
func recordRecent(cmd, filterName, mode string, outCap, errCap *capWriter, stdoutText, stderrText string, code int) {
	if !retentionOpts.Enabled {
		return
	}
	var raw string
	if retentionOpts.RawBodies {
		raw = scrub.Scrub(outCap.String()) + scrub.Scrub(errCap.String())
	}
	recent.Record(retentionOpts, recent.Entry{
		TS:        time.Now().UTC().Format(time.RFC3339Nano),
		Command:   cmd,
		Filter:    filterName,
		Mode:      mode,
		RawBytes:  outCap.total + errCap.total,
		EmitBytes: len(stdoutText) + len(stderrText),
		Exit:      code,
		Emitted:   stdoutText + stderrText,
		Raw:       raw,
	})
}

// Capture runs the command and returns its filtered, scrubbed output as a single
// string plus the exit code. Used by the MCP server, where output is returned as
// a tool result rather than written to stdio. Interactive or streaming commands
// are rejected (they cannot be captured into a tool result), and the child is
// killed if ctx is cancelled.
func Capture(ctx context.Context, reg *filter.Registry, name string, args []string) (string, int, error) {
	if shouldBypass(name, args) {
		return "", -1, fmt.Errorf("ctx-wire: %q is interactive or streaming and cannot be run via run_command; run it directly in a terminal", name)
	}
	execName, err := shim.ResolveRealStrict(name)
	if err != nil {
		return "", 127, fmt.Errorf("ctx-wire: %w", err)
	}
	execArgs := args
	if ps, psArgs, ok := powerShellFallback(name, args); ok {
		execName, execArgs = ps, psArgs
		ctx = withNullStdin(ctx)
	}
	cmdline := commandLine(name, args)
	scrubbedCmd := scrub.Command(name, args)
	spool := tee.NewSpool(scrubbedCmd)
	matched := reg.Find(cmdline)
	out, errOut, hint, code, err := runBuffered(ctx, reg, matched, execName, execArgs, cmdline, scrubbedCmd, spool)
	if err != nil {
		return "", code, err
	}
	var b strings.Builder
	b.WriteString(out)
	b.WriteString(errOut)
	if hint != "" {
		b.WriteString(hint)
		b.WriteByte('\n')
	}
	return b.String(), code, nil
}

// execChild runs name+args with the given output writers, propagating ctx
// cancellation to the child process. incompleteIO reports that the command
// succeeded but a lingering descendant held the pipes past WaitDelay, so its
// post-exit writes were dropped. It is a distinct outcome rather than an error:
// the command did not fail, so callers must keep the captured output and the
// spool and must never emit the generic wrapper-failure message for it.
func execChild(ctx context.Context, name string, args []string, stdout, stderr io.Writer) (code int, incompleteIO bool, err error) {
	cmd := newCommand(ctx, name, args...)
	cmd.Stdin = childStdin(ctx)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	code, err = runAndExitCode(cmd)
	if errors.Is(err, exec.ErrWaitDelay) {
		return code, true, nil
	}
	if err != nil {
		return code, false, fmt.Errorf("ctx-wire: failed to run %q: %w", name, err)
	}
	return code, false, nil
}

// applySafe runs the filter pipeline, falling back to the unfiltered text if the
// filter panics. The fallback is still scrubbed by the caller, so a filter bug
// degrades token savings but never breaks the command or leaks secrets.
func applySafe(f *filter.CompiledFilter, text string, opts filter.ApplyOptions) (result filter.ApplyResult) {
	defer func() {
		if r := recover(); r != nil {
			result = filter.ApplyResult{Output: text}
		}
	}()
	return filter.ApplyWithMetaOptions(f, text, opts)
}

// maybeStripStack collapses library stack frames in s when the opt-in
// [output] strip_stacktraces is enabled. When it collapses anything it sets
// *truncated so the raw (scrubbed) trace stays spooled and the recovery hint
// fires. A no-op when disabled or when s has no recognizable stack trace.
func maybeStripStack(s string, truncated *bool) string {
	if stripstack.Enabled() {
		if stripped, did := stripstack.Strip(s); did {
			*truncated = true
			return stripped
		}
	}
	return s
}

// withTrailingNewline ensures non-empty filtered output ends with exactly one newline.
func withTrailingNewline(s string) string {
	if s == "" || strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}

const (
	jsonModeWhole  = "json"
	jsonModeCapped = "json-capped"
)

// jsonGuard implements the documented "JSON payloads are not reduced" guarantee
// by content. When a filter has ALTERED a complete, valid JSON document on
// stdout (and is not one that intentionally reduces JSON, e.g. jq), the result
// is almost certainly no longer a document a downstream parser accepts: a cap
// cuts it mid-structure, and a match_output rule replaces it outright. It
// returns the text to emit instead: the whole scrubbed document under the
// ceiling, or a replacement notice for an oversize one, never a mid-structure
// cut. ok is false when the guard does not apply and normal filtering stands.
// filterAltered reports whether the filter changed its input at all. Truncation
// is only one of the ways a filter can damage a structured document: a
// match_output rule can replace it wholesale, and strip/keep/replace can leave
// syntactically invalid JSON, neither of which sets Truncated.
func filterAltered(input string, applied filter.ApplyResult) bool {
	return applied.Truncated || applied.Output != input
}

// jsonGuard preserves a complete JSON document that the filter would otherwise
// have altered. altered (not "truncated") is the trigger: gating on truncation
// alone left match_output free to destroy a whole document silently.
func jsonGuard(out string, altered, filterStderr, reducesJSON bool) (text, mode string, ok bool) {
	if !altered || filterStderr || reducesJSON || !filter.IsCompleteJSON(out) {
		return "", "", false
	}
	if len(out) <= filter.MaxJSONPassthrough {
		return withTrailingNewline(scrub.Scrub(out)), jsonModeWhole, true
	}
	return withTrailingNewline(jsonOversizeMarker(len(out))), jsonModeCapped, true
}

func jsonOversizeMarker(n int) string {
	return fmt.Sprintf("[ctx-wire: %d-byte JSON document omitted (over the %d-byte passthrough ceiling)]", n, filter.MaxJSONPassthrough)
}

func runAndExitCode(cmd *exec.Cmd) (int, error) {
	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		// A signal-killed child reports ExitCode() == -1 (a shell surfaces 255);
		// translate it to the conventional 128+signal (137 for SIGKILL) so agents
		// reading exit codes can tell a kill/timeout from a generic failure.
		if code, ok := signalExitCode(ee); ok {
			return code, nil
		}
		return ee.ExitCode(), nil
	}
	// The process already exited successfully; only its I/O pipes were still open
	// when WaitDelay expired, so Go force-closed them. This is never a failed
	// command: os/exec returns ErrWaitDelay only when the process "exits with a
	// successful status code" (exec.go ErrWaitDelay doc), only when "no Cancel
	// call has occurred" (the WaitDelay field doc), and only via
	// `if err == nil { err = ErrWaitDelay }`, so an *ExitError from a nonzero exit
	// always wins. A nonzero exit and a cancelled context therefore cannot reach
	// here. Report the real exit status and hand the error up so the caller can
	// note the descendant output that was dropped.
	if errors.Is(err, exec.ErrWaitDelay) {
		if cmd.ProcessState != nil {
			return cmd.ProcessState.ExitCode(), err
		}
		return 0, err
	}
	// The child never ran. Command-not-found maps to the conventional 127 (what
	// a shell reports) so callers can tell "not installed" from a generic
	// launch failure.
	if errors.Is(err, exec.ErrNotFound) {
		return 127, err
	}
	return 1, err
}

// shouldBypass reports whether the command should run with inherited stdio
// rather than being captured and filtered.
func shouldBypass(name string, args []string) bool {
	bypass, _ := ClassifyBypass(name, args)
	return bypass
}

// ClassifyBypass reports whether a command would bypass capture (run with
// inherited stdio) and, if so, a human-readable reason. It is the single source
// of truth for the bypass decision, used by both the runner and ctx-wire
// explain so the diagnosis can never drift from runtime behavior.
func ClassifyBypass(name string, args []string) (bool, string) {
	return commandpolicy.ClassifyBypass(name, args)
}

func runInherited(ctx context.Context, name string, args []string) (int, error) {
	cmd := newCommand(ctx, name, args...)
	cmd.Stdin = childStdin(ctx)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	code, err := runAndExitCode(cmd)
	if err != nil {
		return code, fmt.Errorf("ctx-wire: failed to run %q: %w", name, err)
	}
	return code, nil
}

// RunRaw runs name+args with stdin/stdout/stderr inherited, the environment
// unmodified, and no filtering or scrubbing, returning the command's own exit
// code (128+signal when signaled). It is the byte-exact passthrough used by
// `run --shim` when no agent is detected, matching the Unix shell shim's
// `exec "$real"`. It deliberately does NOT use newCommand (which injects
// CTX_WIRE_DISABLE_SHIMS and sets up process groups): a true passthrough must
// leave the child's view of the world untouched, including stdin so a statusline
// doing `input=$(cat)` still receives its piped JSON.
func RunRaw(ctx context.Context, name string, args []string) int {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	code, err := runAndExitCode(cmd)
	if err != nil {
		// The resolver guarantees a real exe exists, so a start failure here is
		// rare; surface it as "command not found" rather than a generic 1.
		fmt.Fprintf(os.Stderr, "ctx-wire: failed to run %q: %v\n", name, err)
		return 127
	}
	return code
}

// capWriter accumulates up to max bytes and discards the rest, always reporting
// a full write so the os/exec output copier never blocks or errors. It bounds
// memory for commands that produce huge output.
type capWriter struct {
	buf       bytes.Buffer
	max       int
	total     int // total bytes written, including those discarded past the cap
	truncated bool
}

func (w *capWriter) Write(p []byte) (int, error) {
	w.total += len(p)
	if room := w.max - w.buf.Len(); room > 0 {
		if room >= len(p) {
			w.buf.Write(p)
		} else {
			w.buf.Write(p[:room])
			w.truncated = true
		}
	} else if len(p) > 0 {
		w.truncated = true
	}
	return len(p), nil
}

func (w *capWriter) String() string { return w.buf.String() }

// countWriter forwards writes to w and tallies the bytes (emitted output).
type countWriter struct {
	w io.Writer
	n int
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += n
	return n, err
}

// counter tallies bytes written without forwarding them (raw input).
type counter struct{ n int }

func (c *counter) Write(p []byte) (int, error) {
	c.n += len(p)
	return len(p), nil
}
