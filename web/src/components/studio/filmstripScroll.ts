/** Pixels of horizontal pointer travel that turn a press into a pan instead of a click. */
export const FILMSTRIP_DRAG_THRESHOLD_PX = 6;

export const FILMSTRIP_PAGE_SCROLL_RATIO = 0.85;
export const FILMSTRIP_MIN_PAGE_SCROLL_PX = 120;

const WHEEL_LINE_PX = 16;

export interface WheelRedirectInput {
  deltaX: number;
  deltaY: number;
  /** WheelEvent.deltaMode: 0 pixels, 1 lines, 2 pages. */
  deltaMode: number;
  /** True when the strip's content is wider than its viewport. */
  overflow: boolean;
  /** Viewport width, used when deltaMode is pages. */
  pageSize: number;
  ctrlKey?: boolean;
  metaKey?: boolean;
}

export interface WheelRedirectDecision {
  /** Pixels to add to scrollLeft. Zero leaves native scrolling unchanged. */
  scrollDelta: number;
  /** True when the page itself must not scroll. */
  preventPageScroll: boolean;
}

function wheelScale(deltaMode: number, pageSize: number): number {
  if (deltaMode === 1) return WHEEL_LINE_PX;
  if (deltaMode === 2) return pageSize > 0 ? pageSize : 1;
  return 1;
}

/**
 * Map a wheel event on the filmstrip to a horizontal pan.
 * A mostly-vertical wheel or trackpad swipe becomes horizontal scroll.
 * A mostly-horizontal gesture stays on the horizontal axis.
 * When the strip does not overflow, the wheel is left alone.
 * Ctrl/meta wheel (browser zoom) is left alone.
 */
export function decideWheelRedirect(input: WheelRedirectInput): WheelRedirectDecision {
  const idle: WheelRedirectDecision = { scrollDelta: 0, preventPageScroll: false };
  if (!input.overflow || input.ctrlKey || input.metaKey) return idle;

  const scale = wheelScale(input.deltaMode, input.pageSize);
  const x = input.deltaX * scale;
  const y = input.deltaY * scale;
  if (x === 0 && y === 0) return idle;

  const horizontalGesture = Math.abs(x) > Math.abs(y);
  return {
    scrollDelta: horizontalGesture ? x : y,
    preventPageScroll: true,
  };
}

export function clampScrollLeft(current: number, delta: number, maxScroll: number): number {
  const max = Math.max(0, maxScroll);
  const next = current + delta;
  if (next < 0) return 0;
  if (next > max) return max;
  return next;
}

/** Horizontal travel only. A vertical wobble must not cancel the thumbnail click. */
export function dragExceededClickThreshold(
  deltaX: number,
  threshold: number = FILMSTRIP_DRAG_THRESHOLD_PX,
): boolean {
  return Math.abs(deltaX) >= threshold;
}

export function pageScrollDelta(clientWidth: number, direction: -1 | 1): number {
  const page = Math.max(FILMSTRIP_MIN_PAGE_SCROLL_PX, Math.abs(clientWidth) * FILMSTRIP_PAGE_SCROLL_RATIO);
  return direction * page;
}
