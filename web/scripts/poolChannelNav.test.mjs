import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

test("both pool selectors retain channel order, counts and accessible selection", async () => {
  const vite = await createServer({ optimizeDeps: { noDiscovery: true }, server: { middlewareMode: true, ws: false } });
  try {
    const { PoolChannelNav } = await vite.ssrLoadModule("/src/components/pool/PoolChannelNav.tsx");
    const provider = (id, name, status, active, total) => ({
      descriptor: { id, name, status },
      stats: { active, total },
    });
    const markup = renderToStaticMarkup(createElement(PoolChannelNav, {
      providers: [
        provider("claude", "Claude Web", "planned", 0, 0),
        provider("edge_tts", "Edge TTS", "enabled", 1, 1),
        provider("jianying", "Disabled channel", "disabled", 0, 0),
        provider("chatgpt", "ChatGPT", "enabled", 2, 3),
      ],
      activeProvider: "chatgpt",
      onSelectProvider() {},
    }));

    const selectors = markup.split("<aside");
    assert.equal(selectors.length, 2);
    for (const selector of selectors) {
      const buttons = [...selector.matchAll(/<button\b([^>]*)>(.*?)<\/button>/g)];
      assert.equal(buttons.length, 4);
      assert.deepEqual(buttons.map(([, attrs]) => attrs.includes('aria-pressed="true"')), [false, true, false, false]);
      assert.match(buttons[0][2], /全池总览.*3\/4/);
      assert.match(buttons[1][2], /(?:ChatGPT|GPT).*2\/3/);
      assert.match(buttons[2][2], /Edge\s?TTS.*内置/);
      assert.match(buttons[3][2], /Claude.*Planned/);
      for (const [, , content] of buttons) {
        assert.match(content, /aria-hidden="true"[^>]+pointer-events-none/);
        assert.doesNotMatch(content, /<img[^>]+alt="[^"]+"/);
      }
    }
    assert.match(selectors[1], /Web \/ Cookie 号池.*内置免费服务.*架构预留渠道/);
  } finally {
    await vite.close();
  }
});

test("studio video trigger uses the same mark as the pool and falls back for an unlisted model", async () => {
  const vite = await createServer({ optimizeDeps: { noDiscovery: true }, server: { middlewareMode: true, ws: false } });
  try {
    const { ChannelMark } = await vite.ssrLoadModule("/src/components/branding/ChannelMark.tsx");
    const { VideoModelSelect } = await vite.ssrLoadModule("/src/components/studio/VideoModelSelect.tsx");
    const sampleModels = [
      {
        id: "veo-3-flow",
        name: "Google Flow Veo 3 (Labs 专属)",
        provider: "gemini",
        description: "Flow Veo 3",
        max_duration: 8,
        resolutions: ["1280x720 (16:9)"],
        supports_i2v: true,
        supports_a2v: false,
        is_free_tier: true,
        available: true,
        tag: "Labs Flow 专线",
      },
    ];
    const renderTrigger = (value) => renderToStaticMarkup(createElement(VideoModelSelect, {
      id: "video-studio-model",
      value,
      models: sampleModels,
      onValueChange: () => assert.fail("rendering must not change the selected model"),
    }));

    const known = renderTrigger("veo-3-flow");
    assert.match(known, /role="combobox"/);
    assert.match(known, /Google Flow Veo 3/);
    const mark = (channel) => renderToStaticMarkup(createElement(ChannelMark, { channel }))
      .replace(/^<link[^>]*>/, ""); // React preloads the image outside the trigger.
    assert.ok(known.includes(mark("gemini")));

    const unknown = renderTrigger("fixture-video");
    assert.match(unknown, /fixture-video/);
    assert.ok(unknown.includes(mark("unregistered")));
    assert.doesNotMatch(unknown, /CogVideoX/);
  } finally {
    await vite.close();
  }
});

test("every known pool channel including deepseek renders a dedicated vector brand mark instead of fallback", async () => {
  const vite = await createServer({ optimizeDeps: { noDiscovery: true }, server: { middlewareMode: true, ws: false } });
  try {
    const { ChannelMark } = await vite.ssrLoadModule("/src/components/branding/ChannelMark.tsx");
    const render = (channel) => renderToStaticMarkup(createElement(ChannelMark, { channel }))
      .replace(/^<link[^>]*>/, "");
    const fallbackMarkup = render("unregistered-channel");

    const channels = [
      "all",
      "chatgpt",
      "grok",
      "gemini",
      "meta_muse",
      "jimeng",
      "dashscope",
      "siliconflow",
      "edge_tts",
      "local_tts",
      "claude",
      "deepseek",
    ];
    const seen = new Set();
    for (const channel of channels) {
      const html = render(channel);
      assert.notEqual(html, fallbackMarkup, `channel "${channel}" should not fall back to generic Layers icon`);
      assert.match(html, /aria-hidden="true"[^>]+pointer-events-none/);
      assert.doesNotMatch(html, /\.png\b|data:image\/(?:png|jpeg)/i, `channel "${channel}" should use crisp vector SVG rather than raster artwork`);
      assert.ok(!seen.has(html), `channel "${channel}" should have a distinct brand mark`);
      seen.add(html);
    }

    // DeepSeek specifically uses its dedicated blue whale brand mark & #4D6BFE palette.
    const deepseekHtml = render("deepseek");
    assert.match(deepseekHtml, /#4D6BFE/i);
    assert.match(deepseekHtml, /deepseek\.svg|data:image\/svg\+xml.*(?:%23|#)?4D6BFE/i);
  } finally {
    await vite.close();
  }
});
