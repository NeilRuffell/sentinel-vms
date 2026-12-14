import { useEffect, useState } from "react";

export const RECORDING_LOADING_DELAY = 250;

/** Cancel the reveal if a seek finishes or is superseded before the delay. */
export function scheduleRecordingLoading(show: () => void): () => void {
  const timer = setTimeout(show, RECORDING_LOADING_DELAY);
  return () => clearTimeout(timer);
}

/** Metadata loading only; the tile's existing video buffering/errors stay separate. */
export function RecordingLoading({ active }: { active: boolean }) {
  const [revealed, setRevealed] = useState(false);
  useEffect(() => {
    if (!active) {
      setRevealed(false);
      return;
    }
    return scheduleRecordingLoading(() => setRevealed(true));
  }, [active]);
  const visible = active && revealed;
  return <>
    <span className={`recording-loading${visible ? " visible" : ""}`} aria-hidden="true">
      <i className="recording-loading-spinner" />
      <span>Loading recordings…</span>
    </span>
    <span className="recording-loading-announcement" role="status">
      {visible ? "Loading recordings…" : ""}
    </span>
  </>;
}
