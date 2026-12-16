import { useLayoutEffect } from "react";
import { ErrorBoundary } from "./components/error-boundary";
import { Faq } from "./components/faq";
import { Footer } from "./components/footer";
import { GainDemo } from "./components/gain-demo";
import { GlobePanel } from "./components/globe-panel";
import { Hero } from "./components/hero";
import { SavedByAgent } from "./components/saved-by-agent";
import { SectionKicker } from "./components/section-heading";
import { Stargazers } from "./components/stargazers";
import { TerminalWindow } from "./components/terminal-window";
import { TopBar } from "./components/top-bar";
import { useCommunity } from "./hooks/use-community";
import { useImpact } from "./hooks/use-impact";

export const App = () => {
  // Late community data can push a deep-linked section several screens
  // down on mobile. Follow it only until the visitor starts navigating.
  useLayoutEffect(() => {
    const target = document.getElementById(window.location.hash.slice(1));
    if (!target) {
      return;
    }
    const align = () => target.scrollIntoView({ behavior: "instant" });
    const observer = new ResizeObserver(align);
    const events = new AbortController();
    const stop = () => {
      observer.disconnect();
      events.abort();
    };
    for (const type of [
      "wheel",
      "keydown",
      "touchstart",
      "pointerdown",
      "hashchange",
    ]) {
      window.addEventListener(type, stop, {
        passive: true,
        signal: events.signal,
      });
    }
    align();
    observer.observe(document.body);
    return stop;
  }, []);

  const { stats, version, unavailable } = useImpact();
  const { stars, stargazers } = useCommunity();
  const totals = stats.totals || {};
  const hasData = Number(totals.commands || 0) > 0;

  return (
    <>
      <div className="aurora" aria-hidden="true" />
      <div className="grid-overlay" aria-hidden="true" />
      <div className="grain" aria-hidden="true" />

      <TopBar
        stars={stars}
        live={hasData && !unavailable}
        version={version}
        installs={Number(totals.installs || 0)}
        reports={Number(totals.reports || 0)}
      />

      <main className="relative z-10 flex w-full flex-col items-center gap-flow px-gutter pt-[clamp(36px,5.5vw,76px)] pb-15">
        <Hero stats={stats} />

        <GainDemo />

        <section
          id="community"
          aria-label="Community savings"
          className="flex w-full max-w-term scroll-mt-20 flex-col gap-4"
        >
          <SectionKicker desc="Anonymous reports from the community.">
            Community impact
          </SectionKicker>
          <p className="max-w-3xl text-cap leading-relaxed text-label">
            Community totals show savings before fetches. Your local{" "}
            <a className="text-green underline underline-offset-4" href="#gain">
              ctx-wire gain
            </a>{" "}
            deducts fetch costs and compares the last seven days with the
            previous seven for each agent.
          </p>
          {unavailable ? (
            <p role="status" className="text-cap text-yellow">
              {hasData
                ? "Showing the last available totals. Live updates will retry automatically."
                : "Community totals are unavailable. The local example above still works."}
            </p>
          ) : null}
          {hasData || !unavailable ? <TerminalWindow stats={stats} /> : null}
        </section>

        {hasData || !unavailable ? (
          <ErrorBoundary>
            <div className="w-full max-w-stage">
              <GlobePanel stats={stats} />
            </div>
          </ErrorBoundary>
        ) : null}

        <ErrorBoundary>
          <SavedByAgent stats={stats} />
        </ErrorBoundary>

        <Stargazers stargazers={stargazers} stars={stars} />

        <Faq />
      </main>

      <Footer />
    </>
  );
};
