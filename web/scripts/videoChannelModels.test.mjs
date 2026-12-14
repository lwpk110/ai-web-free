import test from "node:test";
import assert from "node:assert/strict";

import {
  partitionVideoModelGroups,
  resolvePreferredVideoModel,
} from "../src/lib/videoChannelModels.ts";

const SAMPLE_VIDEO_MODELS = [
  {
    id: "THUDM/CogVideoX-5b",
    name: "CogVideoX-5B",
    provider: "siliconflow",
    description: "sf",
    max_duration: 10,
    resolutions: ["720x480"],
    supports_i2v: true,
    supports_a2v: false,
    is_free_tier: true,
    available: false,
    tag: "sf",
  },
  {
    id: "muse-video",
    name: "Meta AI Muse",
    provider: "meta_muse",
    description: "muse",
    max_duration: 10,
    resolutions: ["720x1280"],
    supports_i2v: true,
    supports_a2v: true,
    is_free_tier: true,
    available: true,
    tag: "muse",
  },
  {
    id: "wan-video-v1",
    name: "通义万相 Wanx 2.1",
    provider: "dashscope",
    description: "ds",
    max_duration: 5,
    resolutions: ["1280x720"],
    supports_i2v: true,
    supports_a2v: false,
    is_free_tier: true,
    available: false,
    tag: "ds",
  },
  {
    id: "veo-3",
    name: "Google Veo 3",
    provider: "gemini",
    description: "veo",
    max_duration: 8,
    resolutions: ["1280x720"],
    supports_i2v: true,
    supports_a2v: false,
    is_free_tier: true,
    available: false,
    tag: "veo",
  },
];

test("partitionVideoModelGroups separates available vs unavailable groups and includes dashscope", () => {
  const res = partitionVideoModelGroups(SAMPLE_VIDEO_MODELS);
  assert.deepEqual(
    res.availableGroups.map((g) => g.channel),
    ["meta_muse"]
  );
  assert.deepEqual(
    res.availableModels.map((m) => m.id),
    ["muse-video"]
  );
  assert.deepEqual(
    res.unavailableGroups.map((g) => g.channel),
    ["siliconflow", "dashscope", "gemini"]
  );
});

test("resolvePreferredVideoModel switches off unavailable hardcoded default to first available model", () => {
  assert.equal(
    resolvePreferredVideoModel("THUDM/CogVideoX-5b", SAMPLE_VIDEO_MODELS),
    "muse-video"
  );
  assert.equal(resolvePreferredVideoModel("", SAMPLE_VIDEO_MODELS), "muse-video");
  assert.equal(
    resolvePreferredVideoModel("muse-video", SAMPLE_VIDEO_MODELS),
    "muse-video"
  );
  assert.equal(
    resolvePreferredVideoModel(
      "THUDM/CogVideoX-5b",
      SAMPLE_VIDEO_MODELS.map((m) => ({ ...m, available: false }))
    ),
    ""
  );
});
