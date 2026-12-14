import test from "node:test";
import assert from "node:assert/strict";

import {
  buildChatGPTImageModelCards,
  buildImageChannels,
  buildUnavailableImageChannels,
  guessProviderForModel,
  isChatGPTImageModelId,
  isChatGPTModelId,
} from "../src/lib/imageChannelModels.ts";

const FALLBACK_CHATGPT_CARDS = [
  { id: "gpt-image-2.5-sunburst", desc: "高细节精绘", tag: "精绘" },
  { id: "gpt-image-2.5-flare", desc: "极速草稿", tag: "极速" },
  { id: "gpt-image-2.5", desc: "标准生图", tag: "标准" },
  { id: "gpt-image-2.6", desc: "预览档位", tag: "预览" },
  { id: "gpt-image-1", desc: "兼容别名", tag: "兼容" },
  { id: "dall-e-3", desc: "标准映射", tag: "兼容" },
];

const KNOWN_CARDS = [
  ...FALLBACK_CHATGPT_CARDS,
  { id: "gemini-2.5-flash-image", desc: "Nano Banana", tag: "Gemini生图" },
  { id: "gemini-3-pro-image", desc: "Nano Banana Pro", tag: "Gemini旗舰" },
  { id: "imagen-4", desc: "Imagen 4", tag: "Imagen 4" },
  { id: "imagen-3", desc: "Imagen 3", tag: "Imagen 3" },
  { id: "nano-banana", desc: "Nano Banana", tag: "Nano Banana" },
  { id: "grok-2-image", desc: "xAI Aurora 原生文生图", tag: "生图" },
  { id: "flux-schnell", desc: "FLUX.1 极速生图", tag: "生图" },
];

test("guessProviderForModel and ChatGPT predicates classify non-ChatGPT models accurately", () => {
  assert.equal(guessProviderForModel("gpt-image-2.5-sunburst"), "chatgpt");
  assert.equal(guessProviderForModel("dall-e-3"), "chatgpt");
  assert.equal(guessProviderForModel("gemini-2.5-flash-image"), "gemini");
  assert.equal(guessProviderForModel("imagen-4"), "gemini");
  assert.equal(guessProviderForModel("nano-banana"), "gemini");
  assert.equal(guessProviderForModel("grok-2-image"), "grok");
  assert.equal(guessProviderForModel("flux-schnell"), "siliconflow");
  assert.equal(guessProviderForModel("wanx-v1"), "dashscope");
  assert.equal(guessProviderForModel("jimeng-4.5"), "jimeng");

  assert.equal(isChatGPTModelId("gpt-image-2.5"), true);
  assert.equal(isChatGPTModelId("gemini-2.5-flash-image"), false);
  assert.equal(isChatGPTModelId("grok-2-image"), false);
  assert.equal(isChatGPTImageModelId("gpt-image-2.5"), true);
  assert.equal(isChatGPTImageModelId("dall-e-3"), true);
  assert.equal(isChatGPTImageModelId("gemini-3-pro-image"), false);
  assert.equal(isChatGPTImageModelId("grok-2-image"), false);
});

test("buildChatGPTImageModelCards filters non-ChatGPT models and does not silently fallback when empty", () => {
  const cards = buildChatGPTImageModelCards({
    catalogModels: [
      { id: "gpt-image-2.5-sunburst", category: "image", provider: "chatgpt", subtitle: "精绘", tag: "精绘" },
      { id: "gpt-image-2.5", category: "image", provider: "chatgpt", subtitle: "标准", tag: "标准" },
      { id: "gemini-2.5-flash-image", category: "image", provider: "gemini", subtitle: "Gemini", tag: "生图" },
      { id: "gemini-3-pro-image", category: "image", provider: "chatgpt", subtitle: "误标", tag: "生图" },
      { id: "imagen-4", category: "image", provider: "gemini" },
      { id: "nano-banana", category: "image", provider: "gemini" },
      { id: "grok-2-image", category: "image", provider: "grok" },
      { id: "my-custom-image", category: "image", provider: "custom" },
    ],
    providerImageModels: [
      "gpt-image-2.5-sunburst",
      "gpt-image-1",
      "dall-e-3",
      "gemini-2.5-flash-image",
      "grok-2-image",
    ],
    fallbackCards: FALLBACK_CHATGPT_CARDS,
    knownCards: KNOWN_CARDS,
  });

  assert.deepEqual(
    cards.map((c) => c.id),
    ["gpt-image-2.5-sunburst", "gpt-image-2.5", "gpt-image-1", "dall-e-3"]
  );

  // When both catalog and provider image models are empty, do not fabricate static fallback cards.
  const emptyCards = buildChatGPTImageModelCards({
    catalogModels: [],
    providerImageModels: [],
    fallbackCards: FALLBACK_CHATGPT_CARDS,
    knownCards: KNOWN_CARDS,
  });
  assert.deepEqual(emptyCards, []);
});

test("buildImageChannels only shows ready channels and buildUnavailableImageChannels lists unconfigured/no-quota channels", () => {
  const providers = [
    {
      id: "chatgpt",
      name: "ChatGPT Web",
      status: "enabled",
      available: true,
      image_capable: 5,
      capabilities: ["chat", "image_generation", "image_edit"],
      supported_capabilities: ["chat", "image_generation", "image_edit"],
      image_models: ["gpt-image-2.5-sunburst", "gpt-image-1"],
      stats: { active: 5, total: 10 },
    },
    {
      id: "grok",
      name: "xAI Grok",
      status: "enabled",
      available: true,
      image_capable: 0,
      capabilities: ["chat"],
      supported_capabilities: ["chat", "image_generation"],
      image_models: [],
      image_unavailable_reason: "当前活跃账号均无生图额度（免费账号不含生图能力）",
      stats: { active: 18, total: 61, image_limited: 18 },
    },
    {
      id: "gemini",
      name: "Google Gemini & Flow",
      status: "enabled",
      available: false,
      image_capable: 0,
      capabilities: ["chat", "image_generation"],
      supported_capabilities: ["chat", "image_generation"],
      image_models: [],
      unavailable_reason: "尚未导入账号凭据",
      image_unavailable_reason: "尚未导入账号凭据",
      stats: { active: 0, total: 0 },
    },
    {
      id: "siliconflow",
      name: "SiliconFlow (硅基流动)",
      status: "enabled",
      available: true,
      image_capable: 1,
      capabilities: ["chat", "image_generation"],
      supported_capabilities: ["chat", "image_generation"],
      image_models: ["flux-schnell"],
      stats: { active: 1, total: 1 },
    },
  ];

  const channels = buildImageChannels({
    providers,
    chatgptCatalogModels: [
      { id: "gpt-image-2.5-sunburst", category: "image", provider: "chatgpt", subtitle: "精绘", tag: "精绘" },
    ],
    allImageCatalogModels: [],
    knownCards: KNOWN_CARDS,
  });

  assert.deepEqual(
    channels.map((c) => c.id),
    ["chatgpt", "siliconflow"]
  );

  const unavailable = buildUnavailableImageChannels(
    providers,
    new Set(channels.map((c) => c.id))
  );
  assert.deepEqual(
    unavailable.map((u) => ({ id: u.id, reason: u.reason })),
    [
      { id: "gemini", reason: "尚未导入账号凭据" },
      { id: "grok", reason: "当前活跃账号均无生图额度（免费账号不含生图能力）" },
    ]
  );
});
