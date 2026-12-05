"use client";

import { useEffect, useRef, useState } from "react";

export function CopyJsonButton({ text }: { text: string }) {
  const [feedback, setFeedback] = useState("");
  const timer = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);

  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setFeedback("Copied.");
    } catch {
      setFeedback("Clipboard access denied.");
    }
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setFeedback(""), 2500);
  }

  return (
    <span className="row">
      <button type="button" className="btn btn--sm" onClick={() => void copy()}>
        Copy JSON
      </button>
      <span className="field__hint" role="status">
        {feedback}
      </span>
    </span>
  );
}
