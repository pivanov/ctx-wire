import {
  IconArrowDownRight,
  IconChevronLeft,
  IconChevronRight,
  IconPlayerPause,
  IconPlayerPlay,
  IconTerminal2,
} from "@tabler/icons-react";
import { motion, useReducedMotion } from "motion/react";
import { useEffect, useState } from "react";
import { FILE_EXAMPLE } from "../data";
import { formatBytes, formatInt, topPrograms } from "../format";
import { scaleIn } from "../lib/variants";
import type { TImpactStats } from "../types";

type TFlow = {
  program: string;
  input: number;
  sent: number;
  runs: number;
};

const EXAMPLE: TFlow = {
  program: "cat pricing.go",
  input: FILE_EXAMPLE.raw,
  sent: FILE_EXAMPLE.preview,
  runs: 0,
};
const INTERVAL_MS = 7000;
const averages = (stats: TImpactStats): TFlow[] =>
  topPrograms(stats).flatMap((p) => {
    const raw = Number(p.raw_bytes);
    const runs = Number(p.runs ?? p.count);
    const sent = Number(p.emitted_bytes ?? raw - Number(p.bytes_saved));
    if (
      !p.program ||
      p.program === "other" ||
      !(runs > 0 && raw > sent && sent >= 0)
    ) {
      return [];
    }
    return [{ program: p.program, input: raw / runs, sent: sent / runs, runs }];
  });

export const CompressionFlow = ({ stats }: { stats: TImpactStats }) => {
  const reduce = useReducedMotion();
  const items = averages(stats);
  const count = items.length;
  const [index, setIndex] = useState(0);
  const [paused, setPaused] = useState(false);
  const item = count > 0 ? items[index % count] : EXAMPLE;
  const ratio = item.sent / item.input;
  const pct = Math.min(item.sent > 0 ? 99.9 : 100, 100 * (1 - ratio));

  useEffect(() => {
    if (paused || reduce || count < 2) {
      return;
    }
    // Give each command a full interval, including after manual navigation.
    const timer = window.setInterval(() => {
      if (!document.hidden) {
        setIndex((index + 1) % count);
      }
    }, INTERVAL_MS);
    return () => window.clearInterval(timer);
  }, [count, index, paused, reduce]);

  const step = (direction: number) => {
    setIndex((i) => (i + count + direction) % count);
  };

  return (
    <motion.figure
      variants={reduce ? undefined : scaleIn}
      initial={reduce ? undefined : "hidden"}
      animate="visible"
      className="flow-instrument min-w-0"
      aria-label="Average output per command"
      data-paused={paused || reduce || count < 2}
    >
      <div className="flex items-center justify-between gap-3 border-b border-line-soft px-5 py-3 sm:px-6">
        <code className="min-w-0 truncate text-sm font-bold text-fg">
          <span className="mr-2 text-green">$</span>
          {item.program}
          <span className="ctx-cursor ml-1 inline-block h-3.5 w-1.5 bg-cyan/70 align-middle" />
        </code>
        {count > 1 ? (
          <div className="flex shrink-0 items-center gap-1">
            <button
              type="button"
              className="flow-control"
              aria-label="Previous command"
              onClick={() => step(-1)}
            >
              <IconChevronLeft size={16} />
            </button>
            {!reduce ? (
              <button
                type="button"
                className="flow-control"
                aria-label={paused ? "Play animation" : "Pause animation"}
                onClick={() => setPaused(!paused)}
              >
                {paused ? (
                  <IconPlayerPlay size={14} />
                ) : (
                  <IconPlayerPause size={14} />
                )}
              </button>
            ) : null}
            <button
              type="button"
              className="flow-control"
              aria-label="Next command"
              onClick={() => step(1)}
            >
              <IconChevronRight size={16} />
            </button>
          </div>
        ) : (
          <span className="grid h-8 place-items-center text-xs text-label">
            {item.runs ? "Average" : "Example"}
          </span>
        )}
      </div>
      <dl className="flex justify-between gap-3 px-5 pt-5 text-xs sm:px-6">
        <div>
          <dt className="text-label">Raw output</dt>
          <dd className="mt-1 text-xl font-bold tabular-nums text-cyan sm:text-2xl">
            {formatBytes(item.input)}
          </dd>
        </div>
        <div className="text-right">
          <dt className="text-label">Sent to agent</dt>
          <dd className="mt-1 text-xl font-bold tabular-nums text-green sm:text-2xl">
            {formatBytes(item.sent)}
          </dd>
        </div>
      </dl>
      <WireTrace ratio={ratio} />
      <figcaption className="flex items-center justify-between gap-3 border-t border-line-soft px-5 py-4 font-mono sm:px-6">
        <span className="text-2xs leading-relaxed text-label sm:text-xs">
          {item.runs ? (
            <>
              Avg. across {formatInt(item.runs)}{" "}
              {item.runs === 1 ? "run" : "runs"}
            </>
          ) : (
            "Sample file preview"
          )}
        </span>
        <span className="inline-flex shrink-0 items-center gap-1.5 text-xs font-bold text-green sm:text-sm">
          <IconArrowDownRight size={18} />
          {pct.toFixed(1)}% smaller
        </span>
      </figcaption>
    </motion.figure>
  );
};

// One path per input lane. The output fans out in proportion to the
// retained bytes, keeping a fine trace for even the smallest preview.
const LANES = 29;
const INPUT = Array.from({ length: LANES }, (_, i) => {
  const n = i - (LANES - 1) / 2;
  const offset = Math.abs(n);
  return {
    d: `M -8 ${91 + n * 5.85} H ${20 + ((i * 23) % 40)} C ${144 - offset * 3} ${91 + n * 5.85} 149 ${91 + n * 1.66} 224 ${91 + n * 1.66}`,
    delay: -((i * 0.37) % 3.2),
    opacity: 0.3 + ((i * 11) % 8) / 13,
  };
});

const WireTrace = ({ ratio }: { ratio: number }) => {
  const count = Math.max(1, Math.round(ratio * LANES));
  return (
    <div className="wire-trace" aria-hidden="true">
      <svg
        viewBox="0 0 536 182"
        fill="none"
        strokeLinecap="round"
        aria-hidden="true"
      >
        <g stroke="currentColor" className="text-cyan">
          {INPUT.map(({ d, delay, opacity }) => (
            <g key={d}>
              <path d={d} opacity={opacity * 0.75} />
              <path
                className="wire-pulse"
                d={d}
                strokeWidth={1.6}
                pathLength={100}
                strokeDashoffset={delay * 25}
                style={{ animationDelay: `${delay}s` }}
              />
            </g>
          ))}
        </g>
        <g stroke="currentColor" className="text-green">
          {Array.from({ length: count }, (_, i) => {
            const lane = i - (count - 1) / 2;
            const y = 91 + lane * Math.min(16, 158 / count);
            const d = `M 312 ${91 + lane * 1.66} C 391 ${91 + lane * 1.66} 407 ${y} 494 ${y} H 545`;
            return (
              <g key={d}>
                <path
                  d={d}
                  opacity={0.65}
                  strokeWidth={count <= 4 ? 1.75 : 1}
                />
                <path
                  className="wire-pulse wire-out"
                  d={d}
                  pathLength={100}
                  strokeWidth={count <= 4 ? 3.5 : 2}
                  style={{ animationDelay: `${i * -0.62}s` }}
                />
              </g>
            );
          })}
        </g>
      </svg>
      <div className="wire-chip">
        <IconTerminal2 size={26} stroke={1.8} />
        <span>ctx-wire</span>
      </div>
    </div>
  );
};
