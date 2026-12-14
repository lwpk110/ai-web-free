import assert from "node:assert/strict";
import test from "node:test";
import { eligibleChatModels, resolveSelection } from "../src/lib/chat/selection.ts";
import { fetchChatCatalog, streamChatCompletion } from "../src/api/client.ts";
import { resolveSemanticModelRoute } from "../src/lib/model-router.ts";

test("本次覆盖、会话、预设和全局顺序明确，显式 auto 不被下层覆盖", () => {
  assert.deepEqual(resolveSelection("once", "session", "agent"), { model: "once", source: "override", autoSwitchModel: false });
  assert.equal(resolveSelection(undefined, "auto", "agent").autoSwitchModel, true);
  assert.equal(resolveSelection(undefined, undefined, "agent").source, "agent");
  assert.equal(resolveSelection(undefined, "", undefined, "saved").model, "saved");
  assert.equal(resolveSelection().model, "auto");
});

test("固定会话跳过语义分类，自动模式仍可选择 research", async () => {
  let calls = 0;
  const route = (model) => resolveSemanticModelRoute({
    promptText: "深度研究下雨的原因", selectedModel: model, history: [],
    hasExplicitModelOverride: false, autoSwitchEnabled: resolveSelection(undefined, model).autoSwitchModel,
    availableChatModels: ["research", "gpt-4o"], availableImageModels: [], availableAudioModels: [],
    classifyWithLLM: async () => { calls++; return null; },
  });
  assert.equal((await route("gpt-4o")).targetModel, "gpt-4o");
  assert.equal(calls, 0);
  assert.equal((await route("auto")).targetModel, "research");
  assert.equal(calls, 1);
});

test("绑定本次授权的目录保留未知状态，自动候选排除未知、冷却和不支持图片的模型", async (t) => {
  t.mock.method(globalThis, "fetch", async (url, init) => {
    assert.equal(url, "/v1/models?chat_catalog=1");
    assert.equal(init.cache, "no-store");
    assert.equal(init.headers.Authorization, "Bearer synthetic");
    return Response.json({ data: [
      { id: "text", availability: "available", capabilities: { images: false } },
      { id: "image", availability: "available", capabilities: { images: true } },
      { id: "unknown", availability: "unknown", capabilities: { images: true } },
      { id: "cooldown", availability: "unavailable", capabilities: { images: true } },
    ] });
  });
  const items = await fetchChatCatalog("synthetic");
  assert.deepEqual(eligibleChatModels(items, true), ["image"]);
  assert.deepEqual(eligibleChatModels(items, false), ["text", "image"]);
  assert.deepEqual(eligibleChatModels([], false), []);
});

const frame = 'data: {"choices":[{"delta":{"content":"雨"}}]}\r\n\r\n';
const request = { messages: [], model: "gpt-4o", openuiMode: false, onDelta() {} };

test("分块 UTF-8、CRLF、无换行尾帧、usage 及旧客户端兼容", async (t) => {
  const bytes = new TextEncoder().encode(frame + 'data: {"choices":[{"finish_reason":"stop"}]}\n\ndata: {"choices":[],"usage":{}}');
  t.mock.method(globalThis, "fetch", async (_, init) => {
    assert.equal(init.headers["X-Chat-Mode"], undefined);
    return new Response(new ReadableStream({
      start(controller) {
        for (const byte of bytes) controller.enqueue(Uint8Array.of(byte));
        controller.close();
      },
    }));
  });
  assert.equal(await streamChatCompletion(request), "雨");
});

test("DONE 即释放连接，发送来源并关联请求标识", async (t) => {
  let canceled = false;
  let requestId;
  t.mock.method(globalThis, "fetch", async (_, init) => {
    assert.equal(init.headers["X-Chat-Source"], "session");
    assert.equal(init.headers["X-Chat-Mode"], "fixed");
    return new Response(new ReadableStream({
      start(controller) { controller.enqueue(new TextEncoder().encode(frame + "data: [DONE]\n\n")); },
      cancel() { canceled = true; },
    }), { headers: { "X-Request-ID": "synthetic" } });
  });
  assert.equal(await streamChatCompletion({ ...request, source: "session", mode: "fixed", onRequestId: (id) => requestId = id }), "雨");
  assert.equal(requestId, "synthetic");
  assert.equal(canceled, true);
});

for (const [name, tail] of [["断流", ""], ["流内错误", 'data: {"error":{"message":"失败"}}\n\n'], ["异常事件", "event: error\n"], ["坏帧", "data: {"]]) {
  test(`首字后${name}不报告成功`, async (t) => {
    let received;
    t.mock.method(globalThis, "fetch", async () => new Response(frame + tail));
    await assert.rejects(streamChatCompletion({ ...request, onDelta: (_, full) => received = full }));
    assert.equal(received, "雨");
  });
}

test("取消及非流式 JSON 回退", async (t) => {
  const controller = new AbortController();
  t.mock.method(globalThis, "fetch", async (_, init) => {
    if (!init.signal) return Response.json({ choices: [{ message: { content: "文本" } }] });
    controller.abort();
    return new Response(frame);
  });
  assert.equal(await streamChatCompletion(request), "文本");
  await assert.rejects(streamChatCompletion({ ...request, signal: controller.signal }), { name: "AbortError" });
});

test("只有结束标记或空正文不能报告成功", async (t) => {
  t.mock.method(globalThis, "fetch", async () => new Response("data: [DONE]\n\n"));
  await assert.rejects(streamChatCompletion(request), /有效内容/);
});

test("旧版模型接口缺少权限字段时仍可识别", async (t) => {
  t.mock.method(globalThis, "fetch", async () => Response.json({ data: [{ id: "gpt-4o" }] }));
  assert.equal(await fetchChatCatalog(), undefined);
});
