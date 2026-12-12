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
  return <>{Array.from(locations, key => key && <span className="tl-legend" key={key}>
    {key === "unavailable" ? "▧" : key === "onboard" ? "◉" : "▣"} {labels[key]}
  </span>)}</>;
}
