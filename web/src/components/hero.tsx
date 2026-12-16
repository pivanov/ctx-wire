import {
  IconArrowDown,
  IconArrowUpRight,
  IconCheck,
  IconChevronDown,
  IconCopy,
  IconInfoCircle,
} from "@tabler/icons-react";
import { motion, useReducedMotion } from "motion/react";
import { useEffect, useRef, useState } from "react";
import { useCopy } from "../hooks/use-copy";
import { fadeUp, staggerContainer } from "../lib/variants";
import type { TImpactStats } from "../types";
import { AgentLogo, agentLabel } from "./agent-logos";
import { CompressionFlow } from "./compression-flow";
import { SectionEyebrow } from "./section-heading";

const PRIMARY_AGENTS = ["claude", "codex", "cursor", "gemini", "copilot"];
const MORE_AGENTS = [
  "antigravity",
  "cline",
  "hermes",
  "kilocode",
  "opencode",
  "pi",
  "visualstudio",
  "vscode",
  "windsurf",
];
const AGENTS = [...PRIMARY_AGENTS, ...MORE_AGENTS];

const label = (id: string) =>
  id === "claude" ? "Claude Code" : agentLabel(id);

// Windows PowerShell 5.1 does not follow the 308 redirect to www.
const INSTALL = {
  unix: {
    label: "macOS / Linux",
    prompt: "$",
    command: "curl -fsSL https://ctx-wire.dev/install.sh | sh",
  },
  windows: {
    label: "Windows",
    prompt: ">",
    command: "irm https://www.ctx-wire.dev/install.ps1 | iex",
  },
} as const;

type TOS = keyof typeof INSTALL;
const detectOS = (): TOS =>
  typeof navigator !== "undefined" && /windows/i.test(navigator.userAgent)
    ? "windows"
    : "unix";

const agentFromHash = () => {
  const agent = window.location.hash.slice(1).toLowerCase();
  return AGENTS.includes(agent) ? agent : undefined;
};

export const Hero = ({ stats }: { stats: TImpactStats }) => {
  const reduce = useReducedMotion();
  const v = (variant: typeof fadeUp) => (reduce ? undefined : variant);

  return (
    <section id="top" className="hero-layout w-full max-w-stage">
      <motion.div
        variants={v(staggerContainer)}
        initial={reduce ? undefined : "hidden"}
        animate="visible"
        className="hero-intro min-w-0"
      >
        <SectionEyebrow className="mb-5">For AI coding agents</SectionEyebrow>
        <motion.h1
          variants={v(fadeUp)}
          className="m-0 font-display text-hero font-extrabold text-head"
        >
          Install once.
          <br />
          Save tokens
          <br />
          <span className="bg-linear-to-r from-green to-teal bg-clip-text text-transparent">
            automatically.
          </span>
        </motion.h1>
        <motion.p
          variants={v(fadeUp)}
          className="mt-5 max-w-copy font-mono text-sub text-label"
        >
          ctx-wire trims noisy command output and scrubs secrets locally. If
          Codex or Claude Code often needs more detail, future previews expand.
        </motion.p>
        <motion.div
          variants={v(fadeUp)}
          className="mt-5 flex flex-wrap items-center gap-x-4 gap-y-3 font-mono text-cap sm:gap-x-6"
        >
          <a
            className="group inline-flex items-center gap-2 rounded-full bg-green px-4 py-3 font-bold text-ink transition-colors hover:bg-teal motion-safe:active:scale-[0.98]"
            href="#setup"
          >
            Set up your agent{" "}
            <IconArrowDown
              size={16}
              className="motion-safe:transition-transform group-hover:translate-y-0.5"
            />
          </a>
          <a
            className="inline-flex items-center gap-1.5 text-fg hover:text-green"
            target="_blank"
            rel="noreferrer"
            href="https://github.com/pivanov/ctx-wire#readme"
          >
            Read docs <IconArrowUpRight size={15} />
          </a>
        </motion.div>
      </motion.div>

      <Setup />
      <CompressionFlow stats={stats} />
    </section>
  );
};

const Setup = () => {
  const [agent, setAgent] = useState(() => agentFromHash() ?? "claude");
  const [os, setOS] = useState<TOS>(detectOS);
  const { command, prompt } = INSTALL[os];

  useEffect(() => {
    const onHashChange = () => {
      const next = agentFromHash();
      if (next) {
        setAgent(next);
      }
    };
    window.addEventListener("hashchange", onHashChange);
    return () => window.removeEventListener("hashchange", onHashChange);
  }, []);

  const pickAgent = (id: string) => {
    setAgent(id);
    window.history.replaceState(null, "", `#${id}`);
  };

  return (
    <section
      id="setup"
      aria-label="Set up your agent"
      className="hero-setup min-w-0 scroll-mt-20"
    >
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-3">
        <AgentPicker agent={agent} onSelect={pickAgent} />
        <span className="hidden items-center gap-2 text-xs text-label lg:inline-flex">
          {AGENTS.length} integrations <span aria-hidden="true">·</span> MIT
          license
        </span>
      </div>
      <ol className="mt-5 grid gap-4 md:grid-cols-steps">
        <Step n={1} title="Install" command={command} prompt={prompt}>
          <fieldset
            aria-label="Operating system"
            className="inline-flex items-center gap-0.5 rounded-full bg-white/3 p-1 ring-1 ring-inset ring-line-soft"
          >
            {(Object.keys(INSTALL) as TOS[]).map((key) => (
              <button
                type="button"
                aria-pressed={key === os}
                key={key}
                onClick={() => setOS(key)}
                className="rounded-full px-2.5 py-1.5 font-mono text-2xs font-medium text-label transition-colors hover:text-fg aria-pressed:bg-white/10 aria-pressed:text-head"
              >
                {INSTALL[key].label}
              </button>
            ))}
          </fieldset>
        </Step>
        <Step
          n={2}
          title={`Connect ${label(agent)}`}
          command={`ctx-wire init ${agent}`}
          prompt={prompt}
        />
        <Step
          n={3}
          title="Check savings"
          command="ctx-wire gain"
          prompt={prompt}
        />
      </ol>
      <div className="mt-4 flex flex-wrap items-start justify-between gap-3 text-xs leading-relaxed">
        <div className="flex items-start gap-2 text-label" role="status">
          <IconInfoCircle size={16} className="mt-px shrink-0 text-cyan" />
          <p>
            <SetupHint agent={agent} />
          </p>
        </div>
        <a
          href="#gain"
          className="inline-flex items-center gap-1.5 text-green hover:text-teal"
        >
          Try the gain demo <IconArrowDown size={14} />
        </a>
      </div>
    </section>
  );
};

const SetupHint = ({ agent }: { agent: string }) => {
  switch (agent) {
    case "codex":
      return (
        <>
          Restart Codex and review the hooks in{" "}
          <code className="text-fg">/hooks</code>. Check savings after your next
          session.
        </>
      );
    case "claude":
      return (
        <>
          Restart Claude Code and review any hook prompts. Check savings after
          your next session.
        </>
      );
    case "vscode":
    case "visualstudio":
      return (
        <>
          Restart {label(agent)} and enable the ctx-wire MCP tools in Copilot.
          Check savings after your next session.
        </>
      );
    default:
      return (
        <>
          Restart {label(agent)} and follow any setup prompts. Check savings
          after your next session.
        </>
      );
  }
};

const AgentPicker = ({
  agent,
  onSelect,
}: {
  agent: string;
  onSelect: (id: string) => void;
}) => {
  const more = MORE_AGENTS.includes(agent);
  const mobilePrimary = PRIMARY_AGENTS.slice(0, 2).includes(agent);
  return (
    <fieldset aria-label="Coding agent" className="agent-picker">
      {PRIMARY_AGENTS.map((id) => (
        <button
          key={id}
          type="button"
          className="agent-choice"
          aria-pressed={agent === id}
          onClick={() => onSelect(id)}
        >
          <span
            className={`grid size-4 place-items-center ${id === "cursor" ? "invert" : ""}`}
            aria-hidden="true"
          >
            <AgentLogo name={id} size={16} />
          </span>
          {label(id)}
        </button>
      ))}
      <div
        className={`agent-choice relative ${mobilePrimary ? "" : "active-mobile"}`}
        data-active={more}
      >
        <span className="hidden md:inline">
          {more ? label(agent) : `${MORE_AGENTS.length} more`}
        </span>
        <span className="md:hidden">
          {mobilePrimary ? "More" : label(agent)}
        </span>
        <IconChevronDown size={14} />
        <select
          aria-label="All coding agents"
          className="absolute inset-0 h-full w-full cursor-pointer opacity-0"
          value={agent}
          onChange={(event) => onSelect(event.target.value)}
        >
          {AGENTS.map((id) => (
            <option key={id} value={id}>
              {label(id)}
            </option>
          ))}
        </select>
      </div>
    </fieldset>
  );
};

const Step = ({
  n,
  title,
  command,
  prompt,
  children,
}: {
  children?: React.ReactNode;
  n: number;
  title: string;
  command: string;
  prompt: string;
}) => {
  return (
    <li className="flex min-w-0 flex-col">
      <div className="mb-2 flex items-center justify-between gap-2 md:min-h-9">
        <h2 className="flex items-center gap-2.5 font-mono text-cap font-bold text-head">
          <span className="grid size-5 shrink-0 place-items-center rounded-md bg-green/12 text-2xs text-green ring-1 ring-green/25">
            {n}
          </span>
          {title}
        </h2>
        {children}
      </div>
      <CopyCommand key={command} command={command} prompt={prompt} />
    </li>
  );
};

const CopyCommand = ({
  command,
  prompt,
}: {
  command: string;
  prompt: string;
}) => {
  const [state, copy] = useCopy();
  const refCommand = useRef<HTMLElement>(null);
  const copied = state === "copied";
  return (
    <>
      <button
        type="button"
        onClick={() => copy(command, refCommand.current)}
        aria-label={`Copy ${command}`}
        title={copied ? "Copied" : "Click to copy"}
        className="install-shadow group flex w-full grow items-center gap-2.5 rounded-card border border-line-soft bg-linear-to-b from-panel to-screen px-4 py-3.5 text-left font-mono text-cap transition-colors hover:border-green/40"
      >
        <span className="select-none text-green">{prompt}</span>
        <code
          ref={refCommand}
          className="min-w-0 flex-1 select-text text-pretty leading-relaxed text-fg [overflow-wrap:anywhere]"
        >
          {command.split(/(https:\/\/\S+)/).map((part) =>
            part.startsWith("https://") ? (
              <span className="inline-block max-w-full" key={part}>
                {part}
              </span>
            ) : (
              part
            )
          )}
        </code>
        {copied ? (
          <IconCheck size={16} className="shrink-0 text-green" />
        ) : (
          <IconCopy
            size={16}
            className="shrink-0 text-label transition-colors group-hover:text-green"
          />
        )}
      </button>
      <span
        role="status"
        className={state === "manual" ? "mt-2 text-xs text-yellow" : "sr-only"}
      >
        {state === "manual"
          ? "Clipboard unavailable. Copy the selected command."
          : copied
            ? "Copied"
            : ""}
      </span>
    </>
  );
};
