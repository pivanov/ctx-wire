import { RiArrowDownSLine } from "@remixicon/react";
import { motion, useReducedMotion } from "motion/react";
import { fadeUp, staggerContainer } from "../lib/variants";
import { SectionEyebrow } from "./section-heading";

const ITEMS = [
  {
    q: "Do I need to change how I use Codex or Claude Code?",
    a: (
      <>
        Run <code>ctx-wire init codex</code> or{" "}
        <code>ctx-wire init claude</code> once per agent. Restart the agent and
        review any hook prompts. In Codex, open <code>/hooks</code> to check
        approval. Then work as usual. Run <code>ctx-wire gain</code> after a
        session to check when the hook last ran.
      </>
    ),
  },
  {
    q: "What does ctx-wire gain actually measure?",
    a: (
      <>
        It subtracts the output your agent received and any later fetches from
        the original output size. Reading everything back can cost more than the
        original. Token counts are estimates based on bytes. The local report
        shows each agent’s net savings and compares the last seven days with the
        previous seven. Community totals exclude local fetch costs.
      </>
    ),
  },
  {
    q: "How does automatic adjustment work?",
    a: (
      <>
        If Codex or Claude Code repeatedly fetches a large share of omitted
        output, ctx-wire can expand that filter’s default preview for that
        agent. Small lookups don’t trigger it. The signal comes from the last
        seven days of local gain records, without reading conversations. You can
        turn it off with <code>CTX_WIRE_ADAPTIVE=0</code>.
      </>
    ),
  },
  {
    q: "Can the agent recover a line or function it needs?",
    a: (
      <>
        Yes. When a scrubbed copy is available, the preview includes a handle.
        The agent can use{" "}
        <code>ctx-wire fetch &lt;hash&gt; --symbol Price250</code> for a
        declaration, <code>--match timeout --context 3</code> for matching lines
        or <code>--lines 20-40</code> for a range. A fetch without options
        returns the full copy. The original command doesn’t run again.
      </>
    ),
  },
  {
    q: "Does this work with Playwright and Chrome DevTools?",
    a: (
      <>
        Both <code>init codex</code> and <code>init claude</code> can set up
        compression for supported local browser MCP servers. If you add a server
        later, run init again and restart your agent. Use <code>--no-mcp</code>{" "}
        during setup to leave those servers alone. Disabled and remote servers
        stay untouched.
      </>
    ),
  },
  {
    q: "What happens when a command fails?",
    a: (
      <>
        The agent gets the original exit code. For a long failure, ctx-wire
        keeps the beginning and end, flags omitted lines and can surface earlier
        diagnostics. The agent can retrieve the scrubbed output from disk when a
        fetch handle is present.
      </>
    ),
  },
  {
    q: "What if there’s no filter for a command?",
    a: (
      <>
        ctx-wire still scrubs the output and limits very long results. The
        default ceiling is about 64 KB for output sent to an agent. If the
        command is interactive or runs a dev server or watcher, ctx-wire steps
        aside.
      </>
    ),
  },
  {
    q: "What about pipes and structured output?",
    a: (
      <>
        The hook skips command substitutions. For programs that consume the
        output, complete JSON piped to a tool such as <code>jq</code> or
        redirected to a file passes through intact up to 1 MiB. The agent’s own
        preview can still be shorter.
      </>
    ),
  },
  {
    q: "What about secrets?",
    a: (
      <>
        ctx-wire scrubs recognized credentials from command output and saved
        recovery copies. If the scrubber fails, ctx-wire withholds the affected
        output. Keep using your normal precautions when handling sensitive data.
      </>
    ),
  },
  {
    q: "What leaves my machine?",
    a: (
      <>
        Filtering happens locally. Command text, paths, output and fetch history
        stay on your machine. Anonymous aggregate counts and savings feed the
        community stats. <code>ctx-wire telemetry disable</code> turns off the
        optional program breakdown. Community totals stay on. Use{" "}
        <code>ctx-wire telemetry preview</code> to see the payload.
      </>
    ),
  },
  {
    q: "Which other agents can I connect?",
    a: (
      <>
        Choose from 14 integrations in{" "}
        <a className="text-green underline underline-offset-4" href="#setup">
          setup
        </a>
        . ctx-wire uses hooks or plugins where available, PATH shims for agents
        such as Cline and Windsurf, and MCP tools for VS Code and Visual Studio.
        The{" "}
        <a
          className="text-green underline underline-offset-4"
          href="https://github.com/pivanov/ctx-wire/blob/main/COMMANDS.md"
        >
          command reference
        </a>{" "}
        covers custom filters, optional inspection and troubleshooting.
      </>
    ),
  },
];

export const Faq = () => {
  const reduce = useReducedMotion();
  const v = (variant: typeof fadeUp) => (reduce ? undefined : variant);

  return (
    <motion.section
      id="faq"
      aria-label="Frequently asked questions"
      variants={v(staggerContainer)}
      initial={reduce ? undefined : "hidden"}
      whileInView="visible"
      viewport={{ once: true, amount: 0.1 }}
      className="globe-card-bg scroll-mt-20 w-full max-w-stage rounded-section p-cardpad"
    >
      <SectionEyebrow>faq</SectionEyebrow>

      <motion.div variants={v(staggerContainer)} className="mt-4">
        {ITEMS.map((item) => (
          <motion.div
            key={item.q}
            variants={v(fadeUp)}
            className="border-t border-line-soft first:border-t-0"
          >
            <details className="group">
              <summary className="flex cursor-pointer list-none items-center gap-3 py-4 font-mono text-cap font-bold text-head [&::-webkit-details-marker]:hidden">
                <RiArrowDownSLine
                  size={16}
                  className="shrink-0 text-green transition-transform duration-150 ease-out group-open:rotate-180"
                />
                {item.q}
              </summary>
              <p className="m-0 max-w-4xl pb-5 pl-7 font-mono text-cap leading-relaxed text-label [overflow-wrap:anywhere] [&_code]:text-cyan">
                {item.a}
              </p>
            </details>
          </motion.div>
        ))}
      </motion.div>
    </motion.section>
  );
};
