import assert from "node:assert/strict";
import test from "node:test";
import { compareModels, compareQuestion } from "../src/lib/chat/compare.ts";
import { buildRows, modelKey, parsePreferences } from "../src/lib/chat/modelPreferences.ts";
import { draftSummary, emptyRules, markContext, planContext } from "../src/lib/chat/contextPlan.ts";
import { draftAsset, fillTemplate, templateFields } from "../src/lib/chat/creation.ts";

const messages = Array.from({ length: 21 }, (_, i) => ({
  id: String(i), role: i % 2 ? "assistant" : "user", status: { type: "complete" },
  content: [{ type: "text", text: "正文 " + i }],
}));
const ids = plan => plan.messages.map(m => m.id);

test("固定越过窗口，排除优先，预检与提交范围对齐，重试问题不会被历史标记吞掉", () => {
  const rules = { turns: 2, pinned: ["0"], excluded: ["17", "20"] };
  assert.equal(planContext(messages).messages, messages);
  const result = planContext(messages, "branch", rules);
  assert.deepEqual(ids(result), ["0", "16", "18", "19", "20"]);
  assert.deepEqual(ids(planContext(messages.slice(0, -1), "branch", rules, true)), ids(result).slice(0, -1));
  assert.deepEqual(ids(planContext(messages, "single", rules)), ["20"]);
  assert.deepEqual(ids(planContext(messages, "recent", rules)), ["16", "18", "19", "20"]);
  assert.deepEqual(ids(planContext(messages.slice(6), "branch", rules)), ["16", "18", "19", "20"]);
  const updated = markContext(rules, "0", "excluded");
  assert.deepEqual(updated.pinned, []);
  assert.deepEqual(rules.pinned, ["0"]);
});

test("摘要只替代已确认来源，不跨分支或 Agent 记忆，不改变原始消息", () => {
  const rules = { ...emptyRules, summary: { ids: ["0", "1", "2"], text: "本地确认" } };
  const result = planContext(messages, undefined, rules);
  assert.equal(result.summarized, true);
  assert.equal(result.messages[0].role, "user");
  assert.match(result.messages[0].content[0].text, /本地确认/);
  assert.equal(result.messages[1], messages[3]);
  assert.equal(messages[0].content[0].text, "正文 0");
  for (const plan of [planContext(messages, "recent", rules), planContext(messages.slice(0, 3), "branch", rules),
    planContext(messages.filter(m => m.id !== "1"), undefined, rules)]) {
    assert.equal(plan.summarized, false);
    assert.doesNotMatch(JSON.stringify(plan), /本地确认/);
  }
  const marked = markContext(rules, "1", "excluded");
  assert.ok(!marked.summary);
  assert.doesNotMatch(JSON.stringify(planContext(messages, "branch", marked)), /本地确认|"正文 1"/);
});

test("本地摘录省略附件、工具、未完成和已标记消息，限制预览长度", () => {
  const rows = [...messages, { ...messages[0], id: "a", attachments: [{}] },
    { ...messages[1], id: "b", status: { type: "incomplete" } },
    { ...messages[1], id: "c", content: [{ type: "tool-call" }] }];
  const draft = draftSummary(rows, { ...emptyRules, pinned: ["0"], excluded: ["1"] });
  assert.deepEqual(draft.ids, messages.slice(2).map(m => m.id));
  assert.equal(draft.text.split("\n").length, 12);
});

const catalog = ["a", "b", "auto", "locked", "unknown", "ambiguous", "hidden"].map(id => ({
  id, provider: "demo", capabilities: { images: id === "a", tools: false },
  availability: id === "locked" ? "unavailable" : id === "unknown" ? "unknown" : "available",
}));
catalog.push({ ...catalog[5], provider: "other" });
const policy = { rows: buildRows(catalog, [], [], []), needs: { images: false, tools: false },
  prefs: { ...parsePreferences(null), hidden: [modelKey(catalog[6])] } };
const keys = catalog.slice(0, 2).map(modelKey);

test("对比只允许渠道明确且可用的固定模型，遵循能力要求和隐藏设置", () => {
  assert.deepEqual(compareModels(policy).map(modelKey), keys);
  assert.deepEqual(compareModels({ ...policy, needs: { images: true } }).map(modelKey), keys.slice(0, 1));
  assert.deepEqual(compareModels({ ...policy, unavailable: "未授权" }), []);
});

test("对比前重新校验目录，重复选择或授权变化不触发模型请求", async t => {
  let requests = 0;
  t.mock.method(globalThis, "fetch", async url => {
    requests++;
    assert.equal(url, "/admin/api/v1/chat/models");
    return Response.json({ data: catalog.slice(0, 1) });
  });
  const signal = new AbortController().signal;
  await assert.rejects(compareQuestion(policy, [keys[0], keys[0]], "问题", "", signal, () => {}));
  assert.equal(requests, 0);
  await assert.rejects(compareQuestion(policy, keys, "问题", "", signal, () => {}), /可用状态/);
  assert.equal(requests, 1);
});

test("两路固定选模仅发送原问题，不转发指令或工具，单路失败不覆盖另一侧", async t => {
  const results = [], calls = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    if (url === "/admin/api/v1/chat/models") return Response.json({ data: catalog });
    assert.equal(url, "/admin/api/v1/chat/completions");
    const body = JSON.parse(init.body);
    calls.push(body);
    const headers = new Headers(init.headers);
    assert.equal(headers.get("X-Chat-Mode"), "fixed");
    assert.equal(headers.get("X-OpenUI-Lang"), null);
    if (body.model === "b") return Response.json({ error: { message: "私有诊断" } }, { status: 503 });
    return Response.json({ model: "actual", choices: [{ message: { content: "回答" } }] });
  });
  await compareQuestion(policy, keys, "/image 画面", "", new AbortController().signal, (i, a) => { results[i] = a; });
  assert.equal(calls.length, 2);
  for (const call of calls) assert.deepEqual(call.messages, [{ role: "user", content: "/image 画面" }]);
  assert.equal(results[0].status, "complete");
  assert.equal(results[0].model, "actual");
  assert.equal(results[1].status, "failed");
  assert.doesNotMatch(JSON.stringify(results), /私有诊断/);
});

test("对比中止后两边均不可采用迟到的回复", async t => {
  const controller = new AbortController();
  const results = [];
  t.mock.method(globalThis, "fetch", async url => {
    if (url === "/admin/api/v1/chat/models") return Response.json({ data: catalog });
    queueMicrotask(() => controller.abort());
    return Response.json({ choices: [{ message: { content: "迟到的回复" } }] });
  });
  await compareQuestion(policy, keys, "提问", "", controller.signal, (i, a) => { results[i] = a; });
  assert.deepEqual(results.map(a => a.status), ["stopped", "stopped"]);
});

test("模板保留未填写变量且无需递归替换，工坊只接收可编辑的临时文字", () => {
  const text = "[主题] · [时长] · [主题]";
  assert.deepEqual(templateFields(text), ["主题", "时长"]);
  assert.equal(fillTemplate(text, new Map([["主题", "[时长]"], ["时长", "30 秒"]])), "[时长] · 30 秒 · [时长]");
  assert.equal(fillTemplate(text, new Map()), text);
  const asset = draftAsset("tts", " 文本草稿 ");
  assert.equal(asset.id, "");
  assert.equal(asset.type, "text");
  assert.equal(asset.content, "文本草稿");
  assert.equal(draftAsset("video", "内容").type, "prompt");
});
