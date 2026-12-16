import { useEffect, useRef, useState } from "react";

type TCopyState = "idle" | "copied" | "manual";

export const useCopy = () => {
  const [state, setState] = useState<TCopyState>("idle");
  const refTimer = useRef<number | null>(null);

  useEffect(
    () => () => {
      if (refTimer.current !== null) {
        window.clearTimeout(refTimer.current);
      }
    },
    []
  );

  const copy = async (command: string, element: HTMLElement | null) => {
    if (refTimer.current !== null) {
      window.clearTimeout(refTimer.current);
    }
    try {
      await navigator.clipboard.writeText(command);
      setState("copied");
      refTimer.current = window.setTimeout(() => setState("idle"), 1600);
    } catch {
      const selection = window.getSelection();
      if (element && selection) {
        selection.selectAllChildren(element);
      }
      setState("manual");
    }
  };
  return [state, copy] as const;
};
