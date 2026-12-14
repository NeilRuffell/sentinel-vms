import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, expect, it, vi } from "vitest";
import { RecordingLoading, RECORDING_LOADING_DELAY, scheduleRecordingLoading } from "./RecordingLoading";

afterEach(() => vi.useRealTimers());

it("does not reveal or announce loading on the initial render", () => {
  for (const active of [false, true]) {
    const html = renderToStaticMarkup(<RecordingLoading active={active} />);
    expect(html).not.toContain('recording-loading visible');
    expect(html).toContain('role="status"></span>');
    expect(html).toContain('aria-hidden="true"');
  }
});

it("reveals only after the configured delay", () => {
  vi.useFakeTimers();
  const show = vi.fn();
  scheduleRecordingLoading(show);
  vi.advanceTimersByTime(RECORDING_LOADING_DELAY - 1);
  expect(show).not.toHaveBeenCalled();
  vi.advanceTimersByTime(1);
  expect(show).toHaveBeenCalledTimes(1);
});

it("cancels a quick seek or unmount without a flash", () => {
  vi.useFakeTimers();
  const show = vi.fn();
  const cancel = scheduleRecordingLoading(show);
  vi.advanceTimersByTime(100);
  cancel();
  vi.advanceTimersByTime(RECORDING_LOADING_DELAY);
  expect(show).not.toHaveBeenCalled();
});
