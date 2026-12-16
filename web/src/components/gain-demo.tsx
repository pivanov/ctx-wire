import { IconFileCode } from "@tabler/icons-react";
import { useState } from "react";
import { FILE_EXAMPLE } from "../data";
import { formatBytes, formatInt } from "../format";
import { SectionKicker } from "./section-heading";

const { raw: RAW, preview: PREVIEW, symbol: SYMBOL } = FILE_EXAMPLE;
const READS = [
  {
    label: "Preview only",
    bytes: PREVIEW,
    detail: `The agent finds what it needs in the ${formatBytes(PREVIEW)} preview. No extra reads.`,
  },
  {
    label: "One function",
    bytes: PREVIEW + SYMBOL,
    detail: `The agent reads a ${formatBytes(PREVIEW)} preview, then fetches just Price250 (${formatBytes(SYMBOL)}).`,
  },
  {
    label: "Full file",
    bytes: PREVIEW + RAW,
    detail: `Reading the entire file after the preview adds ${formatBytes(PREVIEW)} of overhead.`,
  },
];

const tokens = (bytes: number) => `~${formatInt(Math.ceil(bytes / 4))}`;

export const GainDemo = () => {
  const [read, setRead] = useState(READS[1]);
  const net = RAW - read.bytes;
  const extra = net < 0;
  const change = Math.abs(net);
  const tone = extra ? "text-yellow" : "text-green";

  return (
    <section
      id="gain"
      aria-label="Gain demo"
      className="grid w-full max-w-term scroll-mt-20 items-center gap-7 md:grid-cols-[1fr_1.2fr] md:gap-gutter"
    >
      <div>
        <SectionKicker>Gain demo</SectionKicker>
        <div role="status" aria-atomic="true">
          <h2 className="mt-4 font-display text-[clamp(28px,3.8vw,40px)] leading-tight font-extrabold tracking-tight text-head">
            <span className={tone}>{((change / RAW) * 100).toFixed(1)}%</span>{" "}
            {extra ? "more" : "fewer"} tokens
          </h2>
          <p className="mt-2 min-h-[2lh] text-balance text-cap leading-relaxed text-label">
            {read.detail}
          </p>
        </div>
        <fieldset className="mt-5 grid grid-cols-3 gap-1 border-b border-line-soft">
          <legend className="sr-only">Choose how much the agent reads</legend>
          {READS.map((option) => (
            <button
              key={option.label}
              type="button"
              aria-pressed={option === read}
              onClick={() => setRead(option)}
              className="-mb-px min-h-11 border-b-2 border-transparent text-2xs font-bold text-label hover:border-line hover:text-fg aria-pressed:border-green aria-pressed:text-green motion-safe:transition-colors sm:text-xs"
            >
              {option.label}
            </button>
          ))}
        </fieldset>
      </div>
      <figure className="grid gap-4 text-2xs sm:text-xs">
        <figcaption className="flex items-center gap-2 text-label">
          <IconFileCode size={16} aria-hidden="true" />
          <span className="font-bold text-fg">pricing.go</span>
          <span>· 500 functions</span>
          <span className="ml-auto">{formatBytes(RAW)}</span>
        </figcaption>
        <TokenMap ratio={change / Math.max(RAW, read.bytes)} tone={tone} />
        <div className="flex justify-between gap-2 tabular-nums text-label">
          <span>
            <b className="text-cyan">{tokens(Math.min(RAW, read.bytes))}</b>{" "}
            {extra ? "tokens in file" : "tokens read"}
          </span>
          <span>
            <b className={tone}>{tokens(change)}</b>{" "}
            {extra ? "extra tokens" : "saved"}
          </span>
        </div>
      </figure>
    </section>
  );
};

// Each column fills from the top so even a small fetch moves individual dots.
const TokenMap = ({ ratio, tone }: { ratio: number; tone: string }) => {
  const used = Math.round((1 - ratio) * 60 * 12);
  const x = Math.floor(used / 12) * 8;
  const y = (used % 12) * 8;
  return (
    <svg viewBox="0 0 480 96" className={`w-full ${tone}`} aria-hidden="true">
      <defs>
        <pattern
          id="token-dot"
          width="8"
          height="8"
          patternUnits="userSpaceOnUse"
        >
          <rect x="1" y="1" width="6" height="6" rx="1.5" fill="white" />
        </pattern>
        <mask id="token-map">
          <rect width="480" height="96" fill="url(#token-dot)" />
        </mask>
      </defs>
      <g mask="url(#token-map)">
        <rect width="480" height="96" fill="currentColor" opacity="0.55" />
        <path
          d={`M0 0 H${x + 8} V${y} H${x} V96 H0 Z`}
          className="fill-cyan motion-safe:transition-[d] motion-safe:duration-300"
        />
      </g>
    </svg>
  );
};
