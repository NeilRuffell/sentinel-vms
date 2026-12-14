import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { SourceLegend, sourceLabel } from "./RecordingSource";

it("renders distinct swatches with matching accessible source labels", () => {
  const spans = [
    { location: "both" },
    { location: "archive" },
    { location: "onboard" },
    { location: "unavailable" },
    { location: "archive" },
  ] as const;
  const html = renderToStaticMarkup(<SourceLegend spans={[...spans]} />);
  expect(html).toContain('aria-label="Recording location"');
  for (const band of spans.slice(0, 4)) {
    expect(html).toContain('data-location="' + band.location + '"');
    expect(html).toContain(sourceLabel(band));
  }
  expect(html.match(/data-location="archive"/g)).toHaveLength(1);
  expect(html.match(/recording-source-swatch/g)).toHaveLength(4);
});

it("omits the location legend for non-mobile footage and absent states", () => {
  expect(renderToStaticMarkup(<SourceLegend spans={[{}]} />)).toBe("");
  const html = renderToStaticMarkup(<SourceLegend spans={[{ location: "onboard" }]} />);
  expect(html).toContain('data-location="onboard"');
  expect(html).not.toContain('data-location="both"');
  expect(html).not.toContain('data-location="unavailable"');
});
