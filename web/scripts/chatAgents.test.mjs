import assert from "node:assert/strict";
import test from "node:test";
import {
  agentDraft, agentError, agentHistory, agentPrompt, agentRoute, exportAgent, importAgent, runAgentDraft,
} from "../src/lib/chat/agents.ts";
import { automatic, buildRows, effectiveChoice, modelKey, parsePreferences } from "../src/lib/chat/modelPreferences.ts";

const catalog = ["plain", "vision", "auto", "blocked", "unknown"].map(id => ({
  id, provider: "demo", display_name: id,
  availability: id === "blocked" ? "unavailable" : id === "unknown" ? "unknown" : "available",
  reason: id === "blocked" ? "model_not_allowed" : "",
  capabilities: { images: id === "vision", tools: false },
}));
const policy = { rows: buildRows(catalog, [], [], []), needs: { images: false, tools: false }, prefs: parsePreferences(null) };
const basic = { name: "编辑", system_prompt: "润色文案", default_model: "auto" };

test("旧角色保留渠道 auto 与能力要求，新配置不继承旧权限偏好", () => {
  const local = { images: false, tools: false, autoProvider: "demo" };
  const draft = agentDraft(basic, local);
  assert.equal(draft.settings.provider, "demo");
  assert.equal(agentRoute(draft, policy, "").automatic, false);
  assert.equal(agentRoute(agentDraft(basic), policy, "").automatic, true);
  assert.deepEqual(agentDraft({ ...basic, settings: { memory: "single", images: true, tools: false } }, local).settings,
    { memory: "single", images: true, tools: false });
  assert.equal(effectiveChoice(undefined, { id: "plain" }, "auto", automatic, "demo").provider, undefined);
  assert.equal(effectiveChoice(undefined, undefined, "vision", automatic, "demo").provider, "demo");
  assert.equal(agentError(agentDraft()), "请填写名称和角色指令");
});

test("自动候选遵循能力和偏好，固定和渠道不匹配、授权未知、媒体型号均阻断", () => {
  const draft = agentDraft(basic);
  draft.settings.images = true;
  assert.equal(agentRoute(draft, policy, "").model, "vision");
  const prefs = { ...policy.prefs, excluded: [modelKey(catalog[1])] };
  assert.match(agentRoute(draft, { ...policy, prefs }, "").error, /自动候选/);
  draft.default_model = "plain";
  assert.match(agentRoute(draft, policy, "").error, /图像/);
  draft.settings.images = false;
  for (const id of ["blocked", "unknown", "missing"]) {
    assert.ok(agentRoute({ ...draft, default_model: id }, policy, "").error);
  }
  draft.settings.provider = "different";
  assert.ok(agentRoute(draft, policy, "").error);
  const rows = buildRows([...catalog, { ...catalog[0], provider: "different" }], [], [], []);
  assert.match(agentRoute(draft, { ...policy, rows }, "").error, /渠道冲突/);
  draft.settings.provider = "demo";
  draft.settings.tools = true;
  assert.match(agentRoute(draft, policy, "").error, /工具/);
});

test("只截取当前分支的用户轮次，输入前预检和发送一致，去除旧附件与工具", () => {
  const all = Array.from({ length: 6 }, (_, id) => [
    { role: "user", id, attachments: id === 0 ? ["old"] : [] }, { role: "assistant", id, content: "tool" },
  ]).flat().slice(0, -1);
  assert.equal(agentHistory(all, undefined), all);
  assert.equal(agentHistory(all, "branch"), all);
  assert.deepEqual(agentHistory(all, "single"), all.slice(-1));
  assert.deepEqual(agentHistory(all, "single", true), []);
  const recent = agentHistory(all, "recent");
  assert.deepEqual(recent, all.slice(4));
  assert.deepEqual(recent.slice(0, -1), agentHistory(all.slice(0, -1), "recent", true));
  assert.equal(all.length, 11);
});

test("导入只生成草稿，导出默认省略资料，不复制身份、版本、历史与授权", () => {
  const raw = { ...basic, id: "preset-copilot", is_builtin: true, revision: 42, versions: [{}], apiKey: "fake",
    settings: { memory: "single", images: false, tools: true, knowledge: "例子", auth: "fake" } };
  const draft = importAgent(JSON.stringify(raw));
  assert.equal("id" in draft, false);
  assert.doesNotMatch(exportAgent(draft), /fake|例子|preset-copilot|is_builtin|revision|versions/);
  assert.deepEqual(importAgent(exportAgent(draft, true)), draft);
  assert.equal(importAgent(JSON.stringify(basic)).settings.memory, "branch");
  for (const data of [{ format: "future", ...basic }, { ...basic, name: " " }, { ...raw, settings: {} },
    { ...basic, system_prompt: "x".repeat(32001) }]) assert.throws(() => importAgent(JSON.stringify(data)));
});

test("试运行只发送草稿和单个问题，AI 辅助只发送任务，不执行快捷命令", async t => {
  const calls = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    assert.equal(init.headers.Authorization, "Bearer synthetic");
    if (url === "/v1/models?chat_catalog=1") return Response.json({ data: catalog });
    assert.equal(url, "/v1/chat/completions");
    assert.equal(init.headers["X-OpenUI-Lang"], undefined);
    const body = JSON.parse(init.body);
    assert.equal(body.tools, undefined);
    calls.push(body);
    return Response.json({ model: "reported", choices: [{ message: { content: "回答" } }] });
  });
  const draft = agentDraft(basic);
  draft.settings.knowledge = "例子";
  for (const assist of [false, true]) {
    const result = await runAgentDraft(draft, policy, "/image 测试", assist, "synthetic", new AbortController().signal, () => {});
    assert.deepEqual(result, { model: "reported", text: "回答" });
  }
  assert.equal(calls.length, 2);
  assert.deepEqual(calls[0].messages, [
    { role: "system", content: agentPrompt(draft) }, { role: "user", content: "/image 测试" },
  ]);
  assert.match(calls[0].messages[0].content, /例子/);
  assert.doesNotMatch(JSON.stringify(calls[1]), /例子|润色文案/);
});

test("执行前重新核验权限，目录失效和取消均不得进入推理", async t => {
  let requests = 0;
  t.mock.method(globalThis, "fetch", async url => {
    assert.equal(url, "/admin/api/v1/chat/models");
    requests++;
    return Response.json({ data: requests === 1 ? [] : catalog });
  });
  const draft = agentDraft({ ...basic, default_model: "plain" });
  const controller = new AbortController();
  const run = () => runAgentDraft(draft, policy, "问题", false, undefined, controller.signal, () => {});
  await assert.rejects(run, /模型权限/);
  controller.abort();
  await assert.rejects(run, { name: "AbortError" });
});

test("导入的占位渠道不能冒充已授权渠道", () => {
  const draft = agentDraft({ ...basic, default_model: "plain" });
  draft.settings.provider = "自定义";
  assert.ok(agentRoute(draft, policy, "").error);
});
