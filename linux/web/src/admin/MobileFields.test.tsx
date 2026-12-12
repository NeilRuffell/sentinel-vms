import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { CameraEditor } from "./CamerasSection";
import { MobileFields } from "./MobileFields";

it("offers mobile settings only in the onboard editor", () => {
  const render = (kind: "rtsp" | "phone" | "mobile") => renderToStaticMarkup(
    <CameraEditor camera={null} servers={[]} groups={[]} recDefaults={null} ingest={null}
      onClose={() => {}} onSaved={() => {}} initialKind={kind} />);
  for (const kind of ["rtsp", "phone"] as const) expect(render(kind)).not.toContain("Automatic archive upload");
  const html = render("mobile");
  expect(html).toContain("Onboard device");
  expect(html).toContain("Automatic archive upload");
  expect(html).not.toContain("Approved networks");
  const enabled = renderToStaticMarkup(<MobileFields servers={[]} setPolicy={() => {}}
    policy={{ automaticArchive: true, retention: "delay", delayHours: 12, persistentMetadata: false }} />);
  expect(enabled).toContain("Approved networks");
  expect(enabled).toContain("Hours to keep");
  expect(enabled).toContain('value="12"');
});

import { sourceLabel, SourceLegend } from "../shared/RecordingSource";
import { mergeSpans } from "../operator/timelineMath";

it("keeps mobile transitions and availability distinct from quality", () => {
  const bands = mergeSpans([
    { start: 10, end: 20, location: "archive" },
    { start: 0, end: 10, location: "onboard", quality: "low" },
    { start: 20, end: 30, location: "unavailable" },
  ]);
  expect(bands.map(b => b.location)).toEqual(["onboard", "archive", "unavailable"]);
  expect(sourceLabel(bands[0])).toBe("Onboard · available · Low-res");
  expect(renderToStaticMarkup(<SourceLegend spans={bands}/>)).toContain("unavailable (last known)");
});
