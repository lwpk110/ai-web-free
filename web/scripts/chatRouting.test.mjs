import assert from "node:assert/strict";
import test from "node:test";
import { eligibleChatModels, resolveSelection } from "../src/lib/chat/selection.ts";
import { fetchChatCatalog, getStoredAdminToken, setStoredAdminToken, streamChatCompletion, subscribeAdminIdentity } from "../src/api/client.ts";
import { resolveSemanticModelRoute } from "../src/lib/model-router.ts";

import {
  automatic, automaticCandidates, buildRows, checkSelection, consumeChoice, effectiveChoice,
  loadPreferences, modelGroups, modelKey, parsePreferences, preferenceKey, withRecent,
} from "../src/lib/chat/modelPreferences.ts";

import {
  commandAt, moveThread, readOrganization, reorderFolders, textReference, timeGroup,
} from "../src/lib/chat/conversation.ts";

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

const needs = { images: false, tools: false };
function entry(id, props = {}) {
  return {
    id, display_name: id, provider: "chatgpt", availability: "available", reason: "",
    capabilities: { images: true, tools: true }, ...props,
  };
}

test("系统智能路由与供应商 auto 在每个选择层都区分，旧会话仍继承原语义", () => {
  const upstream = { id: "auto", provider: "chatgpt" };
  assert.equal(effectiveChoice(upstream, automatic, "agent", automatic).autoSwitchModel, false);
  assert.equal(effectiveChoice(undefined, upstream, "agent", automatic).autoSwitchModel, false);
  assert.equal(effectiveChoice(undefined, undefined, undefined, upstream).autoSwitchModel, false);
  assert.equal(effectiveChoice(automatic, upstream, "agent", upstream).autoSwitchModel, true);
  assert.equal(effectiveChoice(undefined, undefined, "agent", upstream).model, "agent");
  assert.equal(effectiveChoice(undefined, undefined, "auto", upstream).autoSwitchModel, true);
  assert.equal(effectiveChoice(undefined, undefined, "auto", automatic, "chatgpt").autoSwitchModel, false);
});

test("候选为空须中止，隐藏和排除不覆盖固定模型，未知仅能手动使用", () => {
  const rows = [entry("auto"), entry("other"), entry("custom", { availability: "unknown" })];
  const prefs = parsePreferences(null);
  prefs.hidden = [modelKey(rows[0])];
  prefs.excluded = [modelKey(rows[1])];
  const policy = { rows, prefs, needs };
  assert.deepEqual(automaticCandidates(rows, prefs, needs), []);
  assert.match(checkSelection(policy, automatic).conflict, /没有.*候选/);
  assert.equal(checkSelection(policy, rows[0]).conflict, "");
  assert.equal(checkSelection(policy, rows[2]).conflict, "");
  assert.match(checkSelection({ ...policy, rows: [] }, rows[1]).conflict, /找不到/);
  assert.match(checkSelection({ ...policy, rows: [entry("other", { availability: "unavailable", reason: "cooldown" })] }, rows[1]).conflict, /冷却/);
});

test("手动和自动使用相同图像、工具约束，歧义渠道不得执行", () => {
  const rows = buildRows([entry("a"), entry("a", { provider: "other" }), entry("b", {
    capabilities: { tools: false, images: true },
  }), entry("c", { capabilities: { tools: true, images: false } }), entry("d")], [], [], []);
  const policy = { rows, prefs: parsePreferences(null), needs: { images: true, tools: true } };
  assert.deepEqual(checkSelection(policy, automatic).candidates, ["d"]);
  assert.notEqual(modelKey(rows[0]), modelKey(rows[1]));
  for (const row of rows.slice(0, 2)) assert.match(checkSelection(policy, row).conflict, /渠道冲突/);
  assert.match(checkSelection(policy, rows[2]).conflict, /工具/);
  assert.match(checkSelection(policy, rows[3]).conflict, /图像/);
});

test("收藏、最近使用及剩余结果去重，按名称、ID、别名、渠道及本地显示名搜索", () => {
  const rows = [entry("original", { display_name: "公开名", alias: true }), entry("b"), entry("c"), entry("d")];
  const [a, b, c, d] = rows.map(modelKey);
  const prefs = withRecent(withRecent(withRecent(parsePreferences(null), a), b), b);
  prefs.names[a] = "常用";
  prefs.favorites = [a];
  prefs.order = [d, c];
  assert.deepEqual(prefs.recent, [b, a]);
  assert.deepEqual(modelGroups(rows, prefs, "", "", "推荐", false).map(g => g.rows.map(modelKey)), [[a], [b], [d, c]]);
  for (const query of ["公开名", "ORIGINAL", "别名", "ChatGPT", "常用"]) {
    assert.ok(modelGroups(rows, prefs, query, "", "推荐", false)[0].rows.includes(rows[0]));
  }
  assert.equal(rows[0].id, "original");
  assert.equal(modelGroups(rows, prefs, "", "other", "全部", false)[0].rows.length, 0);
});

test("一次性选择仅在对应成功回调消费，旧请求和独立重试不影响新选择", () => {
  const pending = { choice: entry("a"), token: "second" };
  assert.equal(consumeChoice(pending), pending);
  assert.equal(consumeChoice(pending, "first"), pending);
  assert.equal(consumeChoice(pending, "second"), undefined);
});

test("管理员、部署路径和团队授权隔离，旧自定义与默认值只迁移一次，损坏数据可恢复", async () => {
  const store = new Map();
  const storage = { getItem: k => store.get(k) ?? null, setItem: (k, v) => store.set(k, v) };
  const key = await preferenceKey("/", "admin-a", "gateway,team-a");
  for (const args of [["/", "admin-b", "gateway,team-a"], ["/sub", "admin-a", "gateway,team-a"], ["/", "admin-a", "gateway,team-b"]]) {
    assert.notEqual(key, await preferenceKey(...args));
  }
  assert.doesNotMatch(key, /admin-a|gateway|team-a/);
  const legacy = { custom: ["my-model", "my-model"], model: "my-model" };
  const prefs = loadPreferences(storage, "first", legacy);
  assert.deepEqual(prefs.custom, ["my-model"]);
  assert.equal(prefs.defaultChoice.id, "my-model");
  assert.deepEqual(loadPreferences(storage, "second", legacy).custom, []);
  prefs.favorites.push("saved");
  storage.setItem("first", JSON.stringify(prefs));
  assert.deepEqual(loadPreferences(storage, "first").favorites, ["saved"]);
  assert.deepEqual(parsePreferences("{"), parsePreferences(null));
  assert.deepEqual(parsePreferences('{"recent":[1,false],"agents":{"broken":true}}').agents, {});
  const rows = buildRows(undefined, ["old"], prefs.custom, []);
  assert.deepEqual(rows.map(r => r.id), ["old", "my-model"]);
  assert.deepEqual(automaticCandidates(rows, prefs, needs), []);
});

test("历史记录采用响应回报的执行模型，缺省时由适配器使用实际请求 ID", async t => {
  let model;
  t.mock.method(globalThis, "fetch", async () => new Response(
    'data: {"model":"reported","choices":[{"delta":{"content":"ok"}}]}\n\ndata: [DONE]\n\n'
  ));
  await streamChatCompletion({ ...request, onModel: id => model = id });
  assert.equal(model, "reported");
});

test("旧偏好自动补齐个人会话组织，损坏条目不会导致会话重复或消失", () => {
  const empty = { collapsed: false, recentAgents: [], folders: [], starred: [] };
  assert.deepEqual(parsePreferences('{"favorites":["a"]}').organization, empty);
  assert.deepEqual(readOrganization({ folders: false, collapsed: "yes" }), empty);
  const prefs = readOrganization({
    collapsed: true, recentAgents: ["a", 3, "a", "b", "c", "d", "e"], starred: ["id", "id"],
    folders: [null, { id: "1", name: "  项目一 ", threads: ["t", "t"] },
      { id: "2", name: "项目二", threads: ["t", "u"] }, { id: "1", name: "重复" }],
  });
  assert.deepEqual(prefs, { collapsed: true, recentAgents: ["a", "b", "c", "d"], starred: ["id"],
    folders: [{ id: "1", name: "项目一", threads: ["t"] }, { id: "2", name: "项目二", threads: ["u"] }] });
  assert.deepEqual(parsePreferences(JSON.stringify({ organization: prefs })).organization, prefs);
});

test("移动会话和调整项目顺序不改原数据，移出项目保留会话", () => {
  const folders = [{ id: "1", name: "一", threads: ["t"] }, { id: "2", name: "二", threads: ["u"] }];
  const moved = moveThread(folders, "t", "2");
  assert.deepEqual(moved.map(f => f.threads), [[], ["t", "u"]]);
  assert.deepEqual(folders[0].threads, ["t"]);
  assert.deepEqual(moveThread(moved, "t", "").map(f => f.threads), [[], ["u"]]);
  assert.equal(moveThread(folders, "t", "missing"), folders);
  assert.deepEqual(reorderFolders(moved, "2", "1").map(f => f.id), ["2", "1"]);
  assert.equal(reorderFolders(moved, "missing", "1"), moved);
});

test("按本地日期分组，跨月及缺失时间均有归属", () => {
  const now = new Date(2026, 2, 1, 2);
  const cases = [[0, "今天"], [1, "昨天"], [2, "过去 7 天"], [7, "过去 7 天"], [8, "更早"]];
  for (const [age, label] of cases) assert.equal(timeGroup(new Date(2026, 2, 1 - age), now), label);
  assert.equal(timeGroup(new Date(NaN), now), "更早");
});

test("命令仅匹配开头，引用支持中文及光标中段，保留邮件和一般文本", () => {
  assert.deepEqual(commandAt("/op", 3), { token: "/op", start: 0, end: 3 });
  assert.deepEqual(commandAt("检查@历史内容", 5), { token: "@历史", start: 2, end: 5 });
  for (const text of ["test@example.org", "/fix ", "a /fix", "https://example.org", "没有命令", "x".repeat(50000)]) {
    assert.equal(commandAt(text, text.length), undefined);
  }
  const ref = textReference("会话", "周报", "  本周摘要 ");
  assert.equal(ref.contentType, "text/plain");
  assert.deepEqual(ref.content, [{ type: "text", text: "【引用会话 · 周报】\n本周摘要" }]);
  assert.equal(textReference("资产", "空", " "), undefined);
});

test("只采用服务实际报告的正整数输入量，包括 finish_reason 后的 usage 帧", async t => {
  const values = [];
  const send = () => streamChatCompletion({ ...request, onPromptTokens: tokens => values.push(tokens) });
  const fetch = t.mock.method(globalThis, "fetch", async () => new Response(
    frame + 'data: {"choices":[{"finish_reason":"stop"}]}\n\ndata: {"usage":{"prompt_tokens":320}}\n\ndata: [DONE]\n\n'
  ));
  await send();
  for (const prompt_tokens of [0, null, "20", 2.5, 65]) {
    fetch.mock.mockImplementation(async () => Response.json({
      choices: [{ message: { content: "回答" } }], usage: { prompt_tokens },
    }));
    await send();
  }
  assert.deepEqual(values, [320, 65]);
});

test("同页面切换管理身份时通知 Chat，取消订阅后不再回调", t => {
  const previous = globalThis.window;
  t.after(() => {
    if (previous === undefined) delete globalThis.window;
    else globalThis.window = previous;
  });
  const store = new Map();
  globalThis.window = { sessionStorage: {
    getItem: key => store.get(key), setItem: (key, value) => store.set(key, value), removeItem: key => store.delete(key),
  } };
  const seen = [];
  const stop = subscribeAdminIdentity(() => seen.push(getStoredAdminToken()));
  setStoredAdminToken("  test-space-A  ");
  setStoredAdminToken("");
  stop();
  setStoredAdminToken("test-space-B");
  assert.deepEqual(seen, ["test-space-A", ""]);
});
