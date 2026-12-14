import test from "node:test";
import assert from "node:assert/strict";

import {
  buildModelsCatalogFromResponses,
  classifyModel,
} from "../src/lib/modelsCatalogCore.ts";

test("buildModelsCatalogFromResponses never injects static baselines and filters disabled/unavailable providers", () => {
  const empty = buildModelsCatalogFromResponses({
    providers: [],
    modelsResponse: { source: "fallback", data: [] },
    customModels: [],
  });
  assert.deepEqual(empty.models, []);
  assert.deepEqual(empty.chatModels, []);
  assert.deepEqual(empty.imageModels, []);
  assert.deepEqual(empty.videoModels, []);
  assert.deepEqual(empty.audioModels, []);

  const state = buildModelsCatalogFromResponses({
    providers: [
      {
        id: "chatgpt",
        name: "ChatGPT Web",
        status: "enabled",
        available: true,
        image_capable: 2,
        capabilities: ["chat", "image_generation"],
        featured_models: ["gpt-6"],
        image_models: ["gpt-image-2.5-sunburst"],
        stats: { active: 2, total: 5 },
      },
      {
        id: "grok",
        name: "xAI Grok",
        status: "enabled",
        available: true,
        image_capable: 0,
        capabilities: ["chat"],
        featured_models: ["grok-3"],
        // Even if stale image_models were sent, image_capable=0 must block them.
        image_models: ["grok-2-image"],
        stats: { active: 18, total: 61, image_limited: 18 },
      },
      {
        id: "gemini",
        name: "Google Gemini & Flow",
        status: "enabled",
        available: false,
        image_capable: 0,
        capabilities: ["chat", "image_generation", "video_generation"],
        featured_models: ["gemini-2.5-flash", "veo-3"],
        image_models: ["gemini-2.5-flash-image"],
        stats: { active: 0, total: 0 },
      },
      {
        id: "claude",
        name: "Claude Web",
        status: "planned",
        available: false,
        featured_models: ["claude-4-5-sonnet"],
      },
      {
        id: "jianying",
        name: "JianYing TTS",
        status: "disabled",
        available: false,
        featured_models: ["zh_female_shuangkuai"],
      },
      {
        id: "edge_tts",
        name: "Edge-TTS",
        status: "enabled",
        available: true,
        featured_models: ["zh-CN-XiaoxiaoNeural"],
        stats: { active: 1, total: 1 },
      },
      {
        id: "meta_muse",
        name: "Meta AI Muse",
        status: "enabled",
        available: true,
        video_capable: 1,
        featured_models: ["muse-video", "muse-talk"],
        stats: { active: 1, total: 1 },
      },
    ],
    modelsResponse: {
      source: "live",
      data: [{ id: "gpt-6" }, { id: "grok-3" }, { id: "gemini-2.5-flash" }],
    },
    customModels: [],
  });

  // Chat models should only contain live ChatGPT & Grok chat models (no Gemini, Claude, EdgeTTS, MetaMuse, JianYing).
  assert.deepEqual(
    state.chatModels.map((m) => m.id),
    ["gpt-6", "grok-3"]
  );
  // Image models should only contain ChatGPT image model (no grok-2-image, no gemini-2.5-flash-image).
  assert.deepEqual(
    state.imageModels.map((m) => m.id),
    ["gpt-image-2.5-sunburst"]
  );
  // Edge-TTS voices must be classified as audio, never chat.
  assert.deepEqual(
    state.audioModels.map((m) => m.id),
    ["zh-CN-XiaoxiaoNeural"]
  );
  // Meta Muse must be classified as video, never chat.
  assert.deepEqual(
    state.videoModels.map((m) => m.id),
    ["muse-video", "muse-talk"]
  );

  // Source accuracy: upstream models are marked "upstream", descriptor-only models are marked "builtin".
  const gpt6 = state.catalog.find((m) => m.id === "gpt-6");
  const gptImg = state.catalog.find((m) => m.id === "gpt-image-2.5-sunburst");
  assert.equal(gpt6?.source, "upstream");
  assert.equal(gptImg?.source, "builtin");
});

test("classifyModel categorizes multimodal providers accurately", () => {
  assert.equal(classifyModel("flux-schnell", "builtin", "siliconflow").category, "image");
  assert.equal(classifyModel("wanx-v1", "builtin", "dashscope").category, "image");
  assert.equal(classifyModel("jimeng-4.5", "builtin", "jimeng").category, "image");
  assert.equal(classifyModel("THUDM/CogVideoX-5b", "builtin", "siliconflow").category, "video");
  assert.equal(classifyModel("veo-3", "builtin", "gemini").category, "video");
  assert.equal(classifyModel("zh-CN-YunxiNeural", "builtin", "edge_tts").category, "audio");
  assert.equal(classifyModel("cosyvoice-v1", "builtin", "dashscope").category, "audio");
});
