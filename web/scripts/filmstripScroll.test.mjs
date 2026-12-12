import assert from "node:assert/strict";
import test from "node:test";
import {
  FILMSTRIP_DRAG_THRESHOLD_PX,
  clampScrollLeft,
  decideWheelRedirect,
  dragExceededClickThreshold,
} from "../src/components/studio/filmstripScroll.ts";

const wheel = (overrides) => ({
  deltaX: 0,
  deltaY: 0,
  deltaMode: 0,
  overflow: true,
  pageSize: 400,
  ctrlKey: false,
  metaKey: false,
  ...overrides,
});

test("vertical wheel over an overflowing filmstrip scrolls sideways and blocks the page", () => {
  const decision = decideWheelRedirect(wheel({ deltaY: 120 }));
  assert.equal(decision.preventPageScroll, true);
  assert.equal(decision.scrollDelta, 120);
});

test("a horizontal trackpad gesture keeps scrolling on the filmstrip axis", () => {
  const decision = decideWheelRedirect(wheel({ deltaX: -80, deltaY: 4 }));
  assert.equal(decision.preventPageScroll, true);
  assert.equal(decision.scrollDelta, -80);
});

test("a fitted filmstrip does not hijack the wheel", () => {
  const decision = decideWheelRedirect(wheel({ deltaY: 100, overflow: false }));
  assert.deepEqual(decision, { scrollDelta: 0, preventPageScroll: false });
});

test("line-mode wheel ticks are converted to pixels before the axis swap", () => {
  const decision = decideWheelRedirect(wheel({ deltaY: 3, deltaMode: 1 }));
  assert.equal(decision.scrollDelta, 48);
  assert.equal(decision.preventPageScroll, true);
});

test("ctrl or meta wheel is left to the browser", () => {
  assert.deepEqual(decideWheelRedirect(wheel({ deltaY: 100, ctrlKey: true })), {
    scrollDelta: 0,
    preventPageScroll: false,
  });
  assert.deepEqual(decideWheelRedirect(wheel({ deltaX: 40, metaKey: true })), {
    scrollDelta: 0,
    preventPageScroll: false,
  });
});

test("scroll position clamps at both ends", () => {
  assert.equal(clampScrollLeft(10, -40, 200), 0);
  assert.equal(clampScrollLeft(180, 50, 200), 200);
  assert.equal(clampScrollLeft(40, 15, 200), 55);
  assert.equal(clampScrollLeft(0, -10, 0), 0);
});

test("a short pointer move stays a click and a longer horizontal move becomes a drag", () => {
  const below = FILMSTRIP_DRAG_THRESHOLD_PX - 1;
  assert.equal(dragExceededClickThreshold(0), false);
  assert.equal(dragExceededClickThreshold(below), false);
  assert.equal(dragExceededClickThreshold(-below), false);
  assert.equal(dragExceededClickThreshold(FILMSTRIP_DRAG_THRESHOLD_PX), true);
  assert.equal(dragExceededClickThreshold(-FILMSTRIP_DRAG_THRESHOLD_PX), true);
});
