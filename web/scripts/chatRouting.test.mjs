import assert from "node:assert/strict";
import test from "node:test";
import { chatModelReason, eligibleChatModels, resolveSelection } from "../src/lib/chat/selection.ts";
import { AdminUnauthorizedError, ChatCatalogError, fetchChatCatalog, getStoredAdminToken, setStoredAdminToken, streamChatCompletion, subscribeAdminIdentity, uploadOpenAIFile } from "../src/api/client.ts";
import { BranchSamples, taskFor, planModels, sendRoutedChat } from "../src/lib/chat/smartRouting.ts";
import { resolveContextualModelRoute, resolveSemanticModelRoute } from "../src/lib/model-router.ts";

import {
  automatic, automaticCandidates, autoRouteHint, buildRows, checkSelection, consumeChoice, effectiveChoice,
  isCatalogBlocked, loadPreferences, modelGroups, modelKey, parsePreferences, preferenceKey, withRecent,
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

test("目录请求区分管理台直连、自定义网关 Key 与异常状态，不暴露响应内容", async t => {
  const previous = globalThis.window;
  const events = [];
  const store = new Map([["ai_web_free_admin_token", "adm-tok"]]);
  globalThis.window = {
    sessionStorage: {
      getItem: key => store.get(key) ?? null,
      setItem: (key, value) => store.set(key, String(value)),
      removeItem: key => store.delete(key),
    },
    dispatchEvent: ev => { events.push(ev?.type || String(ev)); return true; },
  };
  t.after(() => {
    if (previous === undefined) delete globalThis.window;
    else globalThis.window = previous;
  });

  let status;
  const seen = [];
  const fetch = t.mock.method(globalThis, "fetch", async (url, init) => {
    const h = new Headers(init?.headers);
    seen.push({ url, auth: h.get("Authorization"), admin: h.get("X-Admin-Token") });
    return Response.json({ error: "private-detail" }, { status });
  });
  for (const [code, key, expectedUrl, expectedMsg] of [
    [401, undefined, "/admin/api/v1/chat/models", /ADMIN_TOKEN/],
    [401, "synthetic", "/v1/models?chat_catalog=1", /未通过验证/],
    [403, "synthetic", "/v1/models?chat_catalog=1", /无权访问/],
    [429, undefined, "/admin/api/v1/chat/models", /过于频繁/],
    [503, undefined, "/admin/api/v1/chat/models", /暂不可用/],
  ]) {
    status = code;
    await assert.rejects(fetchChatCatalog(key), err => {
      assert.ok(err instanceof ChatCatalogError);
      assert.equal(err.accessDenied, code === 401 || code === 403);
      assert.equal(err.adminUnauthorized, code === 401 && !key);
      assert.match(err.message, expectedMsg);
      assert.ok(err.message.includes(`HTTP ${code}`));
      assert.doesNotMatch(err.message, /private-detail|synthetic|adm-tok/);
      return true;
    });
    assert.equal(seen.at(-1).url, expectedUrl);
    if (key) {
      assert.equal(seen.at(-1).auth, `Bearer ${key}`);
      assert.equal(seen.at(-1).admin, null);
    } else {
      assert.equal(seen.at(-1).auth, null);
      assert.equal(seen.at(-1).admin, "adm-tok");
    }
  }
  assert.deepEqual(events, ["admin-unauthorized"]);
  assert.equal(fetch.mock.callCount(), 5);
});

test("对话、模型目录与文件上传默认走管理台直连路由，填写自定义网关 API Key 时切换 /v1/*", async t => {
  const previous = globalThis.window;
  const store = new Map([["ai_web_free_admin_token", "adm-secret"]]);
  globalThis.window = {
    sessionStorage: {
      getItem: key => store.get(key) ?? null,
      setItem: (key, value) => store.set(key, String(value)),
      removeItem: key => store.delete(key),
    },
    dispatchEvent: () => true,
  };
  t.after(() => {
    if (previous === undefined) delete globalThis.window;
    else globalThis.window = previous;
  });

  const calls = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    const h = new Headers(init?.headers);
    calls.push({ url, auth: h.get("Authorization"), admin: h.get("X-Admin-Token") });
    if (String(url).includes("models")) {
      return Response.json({ data: [{ id: "gpt-5-3", display_name: "gpt-5-3", provider: "chatgpt", availability: "available", reason: "", capabilities: { images: true, tools: true } }] });
    }
    if (String(url).includes("files")) {
      return Response.json({ id: "file-1", filename: "doc.pdf", bytes: 4 });
    }
    return Response.json({ choices: [{ message: { content: "ok" } }] });
  });

  await fetchChatCatalog();
  await fetchChatCatalog("  sk-gw-custom  ");
  await streamChatCompletion(request);
  await streamChatCompletion({ ...request, apiKey: "  sk-gw-custom  " });
  const file = new File(["test"], "doc.pdf", { type: "application/pdf" });
  await uploadOpenAIFile(file);
  await uploadOpenAIFile(file, "  sk-gw-custom  ");

  assert.deepEqual(calls, [
    { url: "/admin/api/v1/chat/models", auth: null, admin: "adm-secret" },
    { url: "/v1/models?chat_catalog=1", auth: "Bearer sk-gw-custom", admin: null },
    { url: "/admin/api/v1/chat/completions", auth: null, admin: "adm-secret" },
    { url: "/v1/chat/completions", auth: "Bearer sk-gw-custom", admin: null },
    { url: "/admin/api/v1/chat/files", auth: null, admin: "adm-secret" },
    { url: "/v1/files", auth: "Bearer sk-gw-custom", admin: null },
  ]);
});

const frame = 'data: {"choices":[{"delta":{"content":"雨"}}]}\r\n\r\n';
const request = { messages: [], model: "gpt-4o", openuiMode: false, onDelta() {} };

test("分块 UTF-8、CRLF、无换行尾帧、usage 及旧客户端兼容", async (t) => {
  const bytes = new TextEncoder().encode(frame + 'data: {"choices":[{"finish_reason":"stop"}]}\n\ndata: {"choices":[],"usage":{}}');
  t.mock.method(globalThis, "fetch", async (url, init) => {
    assert.equal(url, "/admin/api/v1/chat/completions");
    assert.equal(new Headers(init.headers).get("X-Chat-Mode"), null);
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
  t.mock.method(globalThis, "fetch", async (url, init) => {
    assert.equal(url, "/admin/api/v1/chat/completions");
    const headers = new Headers(init.headers);
    assert.equal(headers.get("X-Chat-Source"), "session");
    assert.equal(headers.get("X-Chat-Mode"), "fixed");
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

test("自动策略使用当前分支的真实样本，隐藏和跨渠道候选不能成为备用", () => {
  const rows = [entry("a"), entry("b"), entry("hidden"), entry("other", { provider: "another" }), entry("research")];
  const prefs = parsePreferences('{"strategy":"unknown"}');
  assert.equal(prefs.strategy, "balanced");
  prefs.hidden = [modelKey(rows[2])];
  const samples = new BranchSamples();
  const ids = [];
  function history(id, model, firstMs) {
    samples.save(id, "one", { task: "general", strategy: "balanced", attempts: [{ model, outcome: "done", firstMs }] });
    ids.push({ id });
  }
  history("1", "b", 150);
  const plan = (task = "general", scope = "one") => planModels({ rows, prefs, needs },
    automaticCandidates(rows, prefs, needs), task, samples.recent(scope, ids));
  assert.deepEqual(plan().models, ["b", "a"]);
  assert.deepEqual(plan("general", "two").models, ["a", "b"]);
  assert.deepEqual(samples.recent("one", [{ id: "another-branch" }]), []);
  assert.equal(plan("code").models[0], "a");
  prefs.strategy = "speed";
  assert.match(plan().reason, /不足/);
  history("2", "b", 100);
  history("3", "a", 900);
  history("4", "a", 800);
  assert.equal(plan().models[0], "b");
  assert.match(plan().reason, /125 ms/);
  prefs.strategy = "quality";
  prefs.qualityModel = modelKey(rows[1]);
  assert.equal(plan().models[0], "b");
  prefs.strategy = "quota";
  prefs.quotaModel = modelKey(rows[2]);
  assert.equal(plan().models[0], "a");
  assert.match(plan().reason, /不可用/);
  prefs.quotaModel = modelKey(rows[1]);
  assert.equal(plan().models[0], "b");
  rows[0].capabilities.context_tokens = 64000;
  rows[1].capabilities.context_tokens = 8000;
  assert.equal(plan("long").models[0], "a");
  prefs.excluded = rows.map(modelKey);
  assert.deepEqual(plan().models, []);
});

test("识别长文、视觉、工具及创作任务，写提示词和配音稿不直接发起创作", () => {
  assert.equal(taskFor("代码", false, false, 0), "code");
  assert.equal(taskFor("继续", false, false, 30000), "long");
  assert.equal(taskFor("看图", true, false, 0), "image");
  assert.equal(taskFor("检索", false, true, 0), "tools");
  assert.equal(taskFor("写配音稿", false, false, 0), "creative");
  const route = promptText => resolveContextualModelRoute({
    promptText, history: [], autoSwitchEnabled: true, hasExplicitModelOverride: false,
    selectedModel: "alpha", availableChatModels: ["alpha", "beta", "research"],
    availableImageModels: [], availableAudioModels: [],
  });
  assert.equal(route("生成一张海报").modality, "image");
  assert.equal(route("帮我写一段生成图片用的提示词").modality, "chat");
  assert.equal(route("给我写一份配音稿").modality, "chat");
  assert.equal(route("请用 beta 写代码").explicit, true);
  assert.equal(route("深度研究光学").targetModel, "research");
});

const trial = (overrides = {}) => ({
  models: ["alpha", "beta", "third", "fourth"],
  messages: [{ role: "user", content: "private-body" }], signal: new AbortController().signal,
  record: { task: "general", strategy: "balanced", source: "agent", reason: "按候选顺序", candidates: 4, attempts: [] },
  onDelta() {}, ...overrides,
});
const unavailable = (status = 503, code = "no_account", retryable = true, wait = "") =>
  Response.json({ error: { code, retryable, message: "private-error" } },
    { status, headers: { "Retry-After": wait, "X-Request-ID": "diag-1" } });
const reply = () => Response.json({ model: "reported", choices: [{ message: { content: "回答" } }] });

for (const [status, code] of [[503, "no_account"], [504, "first_token_timeout"], [429, "model_cooldown"], [502, "upstream_error"]]) {
  test(`网关确认首字前可恢复 ${code}，仅收到一次有效回答`, async t => {
    const calls = [], text = [];
    t.mock.method(globalThis, "fetch", async (_, init) => {
      const headers = new Headers(init.headers);
      assert.equal(headers.get("X-Chat-Recovery"), "single");
      assert.equal(headers.get("X-Chat-Source"), "agent");
      calls.push(JSON.parse(init.body).model);
      return calls.length === 1 ? unavailable(status, code) : reply();
    });
    const options = trial({ onDelta: (_, full) => text.push(full) });
    assert.equal(await sendRoutedChat(options), "回答");
    assert.deepEqual(calls, ["alpha", "beta"]);
    assert.deepEqual(text, ["回答"]);
    const record = options.record;
    assert.equal(record.reported, "reported");
    assert.equal(record.attempts[0].requestId, "diag-1");
    assert.equal(record.attempts[1].outcome, "done");
    assert.doesNotMatch(JSON.stringify(record), /private/);
  });
}

test("首字前总预算、重复候选、Retry-After 和最大次数", async t => {
  const calls = [];
  let wait = "";
  t.mock.method(globalThis, "fetch", async (_, init) => {
    calls.push(JSON.parse(init.body).model);
    return unavailable(503, "upstream_error", true, wait);
  });
  await assert.rejects(sendRoutedChat(trial({ models: ["a", "a", "b", "c", "d"] })));
  assert.deepEqual(calls, ["a", "b", "c"]);
  for (wait of ["600", "invalid"]) {
    calls.length = 0;
    await assert.rejects(sendRoutedChat(trial({ budgetMs: 200 })));
    assert.deepEqual(calls, ["alpha"]);
  }
  await assert.rejects(sendRoutedChat(trial({ models: [] })));
  assert.deepEqual(calls, ["alpha"]);
});

test("固定、附件、工具、无恢复许可、权限、限流、能力和网络中断一律不重发", async t => {
  let response;
  const fetch = t.mock.method(globalThis, "fetch", async () => response());
  for (const [options, make] of [
    [trial({ record: { strategy: "fixed", attempts: [] } }), unavailable],
    [trial({ messages: [{ role: "tool", content: "result" }] }), unavailable],
    [trial({ messages: [{ role: "user", content: [{ type: "file" }] }] }), unavailable],
    [trial(), () => unavailable(503, "no_account", false)],
    [trial(), () => unavailable(403, "model_not_allowed")],
    [trial(), () => unavailable(429, "rate_limited")],
    [trial(), () => unavailable(400, "tools_unsupported")],
    [trial(), () => unavailable(400, "context_exceeded")],
    [trial(), () => Response.json({ error: { code: "admin_unauthorized" } }, { status: 401 })],
    [trial(), () => { throw new TypeError("disconnected"); }],
  ]) {
    response = make;
    const before = fetch.mock.callCount();
    await assert.rejects(sendRoutedChat(options));
    assert.equal(fetch.mock.callCount(), before + 1);
    assert.equal(options.record.attempts.length, 1);
  }
  const adminDenied = trial();
  response = () => Response.json({ error: { code: "admin_unauthorized" } }, { status: 401 });
  await assert.rejects(sendRoutedChat(adminDenied), AdminUnauthorizedError);
  assert.equal(adminDenied.record.attempts[0].outcome, "permission");
});

test("SSE 部分内容后错误、缺终态断流、工具事件后出错不跨模型拼接", async t => {
  let body;
  const fetch = t.mock.method(globalThis, "fetch", async () => new Response(body));
  const error = 'data: {"error":{"code":"no_account","retryable":true}}\n\n';
  for (body of [frame + error, frame, 'data: {"choices":[{"delta":{"tool_calls":[{}]}}]}\n\n' + error]) {
    const text = [];
    const before = fetch.mock.callCount();
    const options = trial({ onDelta: (_, full) => text.push(full) });
    await assert.rejects(sendRoutedChat(options));
    assert.equal(fetch.mock.callCount(), before + 1);
    assert.deepEqual(text, body.startsWith(frame) ? ["雨"] : []);
    if (text.length) assert.equal(options.record.attempts[0].outcome, "interrupted");
  }
});

test("取消等待及本地首字超时不能自动重发", async t => {
  const fetch = t.mock.method(globalThis, "fetch", async (_, init) =>
    new Promise((_, reject) => init.signal.addEventListener("abort", () => reject(init.signal.reason))));
  const timed = trial({ budgetMs: 25 });
  await assert.rejects(sendRoutedChat(timed));
  assert.equal(timed.record.attempts[0].outcome, "timeout");
  const cancel = new AbortController();
  const aborted = trial({ signal: cancel.signal });
  const result = sendRoutedChat(aborted);
  cancel.abort();
  await assert.rejects(result);
  assert.equal(aborted.record.attempts[0].outcome, "canceled");
  assert.equal(fetch.mock.callCount(), 2);
  fetch.mock.mockImplementation(async () => unavailable(503, "no_account", true, "3"));
  const delay = new AbortController();
  const retry = trial({ signal: delay.signal });
  const pending = sendRoutedChat(retry);
  setTimeout(() => delay.abort(), 20);
  await assert.rejects(pending);
  assert.equal(retry.record.attempts[0].outcome, "canceled");
  assert.equal(fetch.mock.callCount(), 3);
});

test("轮到备用候选前再次校验身份、渠道和候选范围", async t => {
  const fetch = t.mock.method(globalThis, "fetch", async () => unavailable());
  const denied = trial({ allowNext: id => { assert.equal(id, "beta"); return false; } });
  await assert.rejects(sendRoutedChat(denied));
  assert.equal(fetch.mock.callCount(), 1);
  assert.equal(denied.record.attempts.length, 1);
});

test("路由记录仅保留经过筛选的请求标识和响应型号", async t => {
  t.mock.method(globalThis, "fetch", async () => Response.json({
    model: "sk-synthetic-secret", choices: [{ message: { content: "ok" } }],
  }, { headers: { "X-Request-ID": "token-secret" } }));
  const options = trial();
  await sendRoutedChat(options);
  assert.doesNotMatch(JSON.stringify(options.record), /secret/);
});

test("目录加载报错时屏蔽静态媒体占位，且选择器内智能路由副标题不重复渲染相同错误", () => {
  assert.equal(isCatalogBlocked([], "服务不可用（HTTP 503）", false), true);
  assert.equal(isCatalogBlocked([entry("gpt-5-3")], "服务不可用（HTTP 503）", false), false);
  assert.equal(isCatalogBlocked([entry("gpt-5-3")], "权限不足（HTTP 401）", true), true);
  assert.equal(isCatalogBlocked([entry("gpt-5-3")], undefined, false), false);
  assert.equal(autoRouteHint("管理端未解锁（HTTP 401）", "管理端未解锁（HTTP 401）", 0), "目录暂未就绪，恢复后可自动选择");
  assert.equal(autoRouteHint("没有符合条件的自动候选", undefined, 0), "没有符合条件的自动候选");
  assert.equal(autoRouteHint("", undefined, 3), "由系统按意图选择 · 3 个对话候选");
});

test("生图模型保留后端真实可用状态、支持生图/识图分栏置顶、推荐分节折叠长尾模型并忽略连字符搜索", () => {
  const catalog = [
    entry("auto"),
    entry("gpt-6"),
    entry("grok-3", { provider: "grok", capabilities: { images: false, tools: false } }),
    entry("grok-plugins-4p5-excel", { provider: "grok", capabilities: { images: false, tools: false } }),
    entry("imagine-agent-mode", { provider: "grok", capabilities: { images: false, tools: false } }),
    entry("chatgpt_alpha_model_external_access_reserved_gate_13"),
    entry("grok-2-image", { provider: "grok", kind: "image", availability: "unavailable", reason: "image_plan_required", capabilities: { images: false, tools: false } }),
    entry("gpt-image-2.5", { provider: "chatgpt", kind: "image", availability: "available", reason: "", capabilities: { images: false, tools: false } }),
    entry("gpt-image-2.5-sunburst", { provider: "chatgpt", kind: "image", availability: "available", reason: "", capabilities: { images: false, tools: false } }),
    entry("gpt-image-2.6", { provider: "chatgpt", kind: "image", availability: "available", reason: "", capabilities: { images: false, tools: false } }),
  ];
  // 静态 media 中的同名生图模型不应覆盖后端返回的真实可用状态。
  const rows = buildRows(catalog, [], [], [
    { id: "gpt-image-2.5", provider: "chatgpt", category: "image" },
    { id: "grok-2-image", provider: "grok", category: "image" },
    { id: "tts-1", provider: "chatgpt", category: "audio" },
  ]);
  const prefs = parsePreferences(null);

  // 1. 后端生图模型不进入对话自动候选，且保留真实状态与原因文案。
  assert.deepEqual(eligibleChatModels(catalog, false), [
    "auto", "gpt-6", "grok-3", "grok-plugins-4p5-excel", "imagine-agent-mode",
    "chatgpt_alpha_model_external_access_reserved_gate_13",
  ]);
  assert.equal(rows.find(r => r.id === "gpt-image-2.5")?.availability, "available");
  assert.equal(rows.find(r => r.id === "grok-2-image")?.availability, "unavailable");
  assert.equal(chatModelReason(rows.find(r => r.id === "grok-2-image")), "当前方案不含生图额度");
  assert.equal(chatModelReason({ id: "x", display_name: "x", provider: "grok", availability: "unavailable", reason: "image_quota_exhausted", capabilities: { images: false, tools: false } }), "生图额度已用尽");

  // 2. 「生图」Tab 仅含生图模型，且可用模型排在不可用模型前面。
  const genGroups = modelGroups(rows, prefs, "", "", "生图", false);
  assert.equal(genGroups.length, 1);
  assert.equal(genGroups[0].label, "生图模型");
  assert.deepEqual(genGroups[0].rows.map(r => r.id), ["gpt-image-2.5", "gpt-image-2.5-sunburst", "gpt-image-2.6", "grok-2-image"]);

  // 3. 「识图」Tab 仅含支持传图的对话模型，不含生图模型。
  const visionGroups = modelGroups(rows, prefs, "", "", "识图", false);
  assert.deepEqual(visionGroups[0].rows.map(r => r.id), ["auto", "gpt-6", "chatgpt_alpha_model_external_access_reserved_gate_13"]);

  // 4. 兼容「图像」筛选：置顶「生图模型」，下方展示「支持识图/传图」。
  const imgGroups = modelGroups(rows, prefs, "", "", "图像", false);
  assert.deepEqual(imgGroups.map(g => g.label), ["生图模型", "支持识图/传图"]);
  assert.equal(imgGroups[0].rows[0].id, "gpt-image-2.5");

  // 5. 「推荐」Tab 单独分节展示「生图模型」，并将长尾插件/实验模型折叠在最后。
  const recGroups = modelGroups(rows, prefs, "", "", "推荐", false);
  const nonEmpty = recGroups.filter(g => g.rows.length > 0);
  assert.deepEqual(nonEmpty.map(g => g.label), ["对话模型", "生图模型", "语音模型", "扩展与实验模型"]);
  assert.deepEqual(nonEmpty[0].rows.map(r => r.id), ["auto", "gpt-6", "grok-3"]);
  assert.deepEqual(nonEmpty[1].rows.map(r => r.id), ["gpt-image-2.5", "gpt-image-2.5-sunburst", "gpt-image-2.6", "grok-2-image"]);
  assert.equal(nonEmpty[3].collapsedByDefault, true);
  assert.deepEqual(nonEmpty[3].rows.map(r => r.id), ["grok-plugins-4p5-excel", "imagine-agent-mode", "chatgpt_alpha_model_external_access_reserved_gate_13"]);

  // 6. 忽略连字符/下划线/空格搜索：image2.5 命中 gpt-image-2.5*，不误中 gpt-image-2.6。
  for (const q of ["image2.5", "image 2.5", "gpt_image_2.5", "IMAGE-2.5"]) {
    const found = modelGroups(rows, prefs, q, "", "推荐", false)[0].rows.map(r => r.id);
    assert.deepEqual(found, ["gpt-image-2.5", "gpt-image-2.5-sunburst"]);
  }
  assert.ok(modelGroups(rows, prefs, "生图", "", "推荐", false)[0].rows.some(r => r.id === "gpt-image-2.5"));
});
