# ctx-wire

**Stop paying tokens for noisy command output.**

AI coding agents run constant shell commands, build, test, install, lint,
search, git, and read every line of the output into their context. Most of it is
noise you pay tokens for. ctx-wire sits between the agent and the shell: it
compresses that output with declarative filters, scrubs secrets, and hands back
a short result, while keeping the full (scrubbed) log on disk for when a command
fails. Wire it into your agent once; from then on it works transparently.

**[ctx-wire.dev](https://ctx-wire.dev)**

## Why ctx-wire

- **Automatic token savings.** The noisiest commands, package installs, test
  runs, linters, searches, collapse to the signal the agent actually needs.
- **Transparent.** One `ctx-wire init <agent>` and commands are filtered through
  the agent's hook (or PATH shims for steering-only agents). Nothing changes
  about how you or the agent work.
- **Recoverable.** On large reads and diffs, ctx-wire can point to omitted
  declarations and changes. On failures it can surface earlier diagnostics.
  The agent can recover just the matching lines from a scrubbed local copy.
- **Adaptive.** If the same agent repeatedly fetches large parts of a result,
  ctx-wire keeps more context for that filter. This works locally without
  reading your conversations.
- **Measurable.** `ctx-wire gain` shows net bytes saved after recovery,
  approximate token savings, recent hook activity and per-agent trends.
- **MCP output too.** `ctx-wire init codex` and `ctx-wire init claude` recognize
  local Chrome DevTools and Playwright MCP servers and compress browser
  snapshots. Use `--no-mcp` to skip this step.
- **Extensible.** Filters are declarative TOML. Pull community filters, publish
  your own, or scaffold a new one from a real command transcript.
- **Works with your stack.** Claude Code, Cursor, Codex, Gemini, GitHub Copilot,
  Cline, Windsurf, Kilo Code, and more, plus MCP for editors that prefer tools.

## Quick start

```sh
curl -fsSL https://ctx-wire.dev/install.sh | sh   # macOS/Linux, installs to ~/.local/bin
ctx-wire init codex                               # or ctx-wire init claude
```

Restart your agent and review its hook prompts. In [Codex](https://developers.openai.com/codex/hooks/),
open `/hooks` or Settings → Hooks. Use your agent as usual, then check
`ctx-wire gain` whenever you want to see the results. You can initialize
both agents on the same machine.

On Windows (PowerShell), install per-user with no admin:

```powershell
irm https://www.ctx-wire.dev/install.ps1 | iex    # add -Machine (elevated) for machine-wide
ctx-wire init copilot                             # or vscode, visualstudio, claude, ...
```

Upgrade anytime with `ctx-wire update` (checksum-verified, atomic, with
rollback) on macOS, Linux, and Windows.

## Documentation

- **[COMMANDS.md](COMMANDS.md)** - every command, with deep dives on `explain`,
  `tune`, `doctor`, the agent integrations behind `init`, and filters & trust.
- **[CONFIGURATION.md](CONFIGURATION.md)** - `config.toml`, gain storage,
  telemetry, and environment variables.
- **[FILTERS.md](FILTERS.md)** covers writing your own filters: the TOML schema,
  the transform pipeline, inline tests, and the publish flow.
- **[TROUBLESHOOTING.md](TROUBLESHOOTING.md)** - common problems and known
  limitations.
- **[DEVELOPMENT.md](DEVELOPMENT.md)** - build from source, the `just` tasks, and
  release packaging.
- **[ctx-wire.dev](https://ctx-wire.dev)** - website and impact stats.

## Backed by

[LogicStar AI](https://logicstar.ai) · [SashiDo.io](https://www.sashido.io)

## License

[MIT](LICENSE). Free and open source.
