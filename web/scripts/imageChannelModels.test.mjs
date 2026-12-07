import test from "node:test";
import assert from "node:assert/strict";

import {
  buildChatGPTImageModelCards,
  buildImageChannels,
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

test("buildChatGPTImageModelCards filters out Gemini, Grok, and custom non-ChatGPT models", () => {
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
});

test("buildImageChannels isolates chatgpt while keeping gemini and grok channels intact", () => {
  const mixedCatalog = [
    { id: "gpt-image-2.5-sunburst", category: "image", provider: "chatgpt", subtitle: "高细节精绘", tag: "精绘" },
    { id: "gpt-image-2.5", category: "image", provider: "chatgpt", subtitle: "标准生图", tag: "标准" },
    { id: "gpt-image-1", category: "image", provider: "chatgpt", subtitle: "兼容别名", tag: "兼容" },
    { id: "dall-e-3", category: "image", provider: "chatgpt", subtitle: "标准映射", tag: "兼容" },
    { id: "gemini-2.5-flash-image", category: "image", provider: "gemini", subtitle: "Nano Banana", tag: "Gemini生图" },
    { id: "gemini-3-pro-image", category: "image", provider: "gemini", subtitle: "Nano Banana Pro", tag: "Gemini旗舰" },
    { id: "imagen-4", category: "image", provider: "gemini", subtitle: "Imagen 4", tag: "Imagen 4" },
    { id: "imagen-3", category: "image", provider: "gemini", subtitle: "Imagen 3", tag: "Imagen 3" },
    { id: "nano-banana", category: "image", provider: "gemini", subtitle: "Nano Banana", tag: "Nano Banana" },
    { id: "grok-2-image", category: "image", provider: "grok", subtitle: "xAI Aurora", tag: "生图" },
  ];

  const channels = buildImageChannels({
    providers: [
      {
        id: "gemini",
        name: "Google Gemini & Flow",
        status: "enabled",
        capabilities: ["chat", "image_generation"],
        image_models: [
          "gemini-2.5-flash-image",
          "gemini-3-pro-image",
          "imagen-3",
          "imagen-4",
          "nano-banana",
        ],
      },
      {
        id: "grok",
        name: "xAI Grok",
        status: "enabled",
        capabilities: ["chat", "image_generation"],
        image_models: ["grok-2-image"],
      },
      {
        id: "chatgpt",
        name: "ChatGPT Web",
        status: "enabled",
        capabilities: ["chat", "image_generation", "image_edit"],
        image_models: [
          "gpt-image-2.5-sunburst",
          "gpt-image-2.5-flare",
          "gpt-image-2.5",
          "gpt-image-2.6",
          "gpt-image-1",
          "dall-e-3",
        ],
      },
    ],
    chatgptCatalogModels: mixedCatalog.filter((m) => m.provider === "chatgpt"),
    allImageCatalogModels: mixedCatalog,
    fallbackChatGPTCards: FALLBACK_CHATGPT_CARDS,
    knownCards: KNOWN_CARDS,
  });

  assert.deepEqual(
    channels.map((c) => c.id),
    ["chatgpt", "gemini", "grok"]
  );

  const chatgptChannel = channels.find((c) => c.id === "chatgpt");
  assert.ok(chatgptChannel);
  assert.deepEqual(
    chatgptChannel.models.map((m) => m.id),
    [
      "gpt-image-2.5-sunburst",
      "gpt-image-2.5",
      "gpt-image-1",
      "dall-e-3",
      "gpt-image-2.5-flare",
      "gpt-image-2.6",
    ]
  );
  assert.equal(
    chatgptChannel.models.some(
      (m) =>
        m.id.includes("gemini") ||
        m.id.includes("imagen") ||
        m.id.includes("nano-banana") ||
        m.id.includes("grok")
    ),
    false
  );

  const geminiChannel = channels.find((c) => c.id === "gemini");
  assert.ok(geminiChannel);
  assert.deepEqual(
    geminiChannel.models.map((m) => m.id),
    [
      "gemini-2.5-flash-image",
      "gemini-3-pro-image",
      "imagen-3",
      "imagen-4",
      "nano-banana",
    ]
  );

  const grokChannel = channels.find((c) => c.id === "grok");
  assert.ok(grokChannel);
  assert.deepEqual(
    grokChannel.models.map((m) => m.id),
    ["grok-2-image"]
  );
});
