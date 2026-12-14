import type { Timeline } from "./api";
import "./recordingSource.css";

type Band = Pick<Timeline["spans"][number], "quality" | "location">;
const labels = {
  onboard: "Onboard · available",
  unavailable: "Onboard · unavailable (last known)",
  archive: "Server archive",
  both: "Server archive · also onboard",
};

export function sourceLabel(s: Band) {
  const label = [s.location && labels[s.location], s.quality === "low" && "Low-res"].filter(Boolean);
  return label.length ? label.join(" · ") : undefined;
}

export function SourceLegend({ spans }: { spans: Band[] }) {
  const locations = new Set(spans.map(s => s.location));
  const visible = (["onboard", "archive", "both", "unavailable"] as const).filter(key => locations.has(key));
  if (!visible.length) return null;
  return <span className="recording-source-legend" role="group" aria-label="Recording location">
    {visible.map(key => <span className="recording-source-item" key={key}>
      <i className="recording-source-swatch" data-location={key} aria-hidden="true" />
      {labels[key]}
    </span>)}
  </span>;
}
