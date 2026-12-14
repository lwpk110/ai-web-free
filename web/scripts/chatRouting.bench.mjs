// 只计本地选模。故障测试拦截 fetch，不能用来推算线上可用率。
import assert from "node:assert/strict";
import { performance } from "node:perf_hooks";
import { automatic, checkSelection, parsePreferences } from "../src/lib/chat/modelPreferences.ts";
import { BranchSamples, planModels, sendRoutedChat, taskFor } from "../src/lib/chat/smartRouting.ts";
import { resolveContextualModelRoute } from "../src/lib/model-router.ts";

const prefs = parsePreferences(null);
const rows = Array.from({ length: 100 }, (_, i) => ({
  id: "model-" + i, provider: "synthetic", availability: "available",
  capabilities: { images: i % 2 === 0, tools: true, context_tokens: i % 3 ? 8000 : 64000 },
}));
const policy = { rows, prefs, needs: { images: false, tools: false } };
const samples = new BranchSamples();
const history = Array.from({ length: 5000 }, (_, i) => ({ id: String(i), content: "一条历史消息", role: i % 2 ? "assistant" : "user" }));
const timings = [];
for (let i = 0; i < 1050; i++) {
  const promptText = "整理全文";
  const start = performance.now();
  const candidates = checkSelection(policy, automatic).candidates;
  const task = taskFor(promptText, false, false, history.reduce((n, m) => n + m.content.length, 0));
  const plan = planModels(policy, candidates, task, samples.recent("bench", history));
  const route = resolveContextualModelRoute({
    promptText, history, selectedModel: plan.models[0], autoSwitchEnabled: true,
    hasExplicitModelOverride: false, availableChatModels: candidates, availableImageModels: [], availableAudioModels: [],
  });
  const elapsed = performance.now() - start;
  assert.ok(candidates.includes(route.targetModel));
  if (i >= 50) timings.push(elapsed);
}
timings.sort((a, b) => a - b);
console.log("100 个模型，5000 条纯文本历史，预热 50 次，1000 次选模 P95", timings[949].toFixed(3), "ms");

const original = globalThis.fetch;
const faults = [[503, "no_account"], [504, "first_token_timeout"], [429, "model_cooldown"], [502, "upstream_error"]];
let recovered = 0, calls = 0;
try {
  for (let i = 0; i < 100; i++) {
    const [status, code] = faults[i % faults.length];
    globalThis.fetch = async (_, init) => {
      calls++;
      if (JSON.parse(init.body).model === "main") return Response.json({ error: { code, retryable: true } }, { status });
      return new Response('data: {"choices":[{"delta":{"content":"ok"}}]}\n\ndata: [DONE]\n\n');
    };
    const record = { strategy: "balanced", source: "session", attempts: [] };
    const result = await sendRoutedChat({
      record, models: ["main", "backup"], messages: [{ role: "user", content: "hello" }],
      signal: new AbortController().signal, onDelta() {},
    });
    if (result === "ok" && record.attempts.length === 2 && record.attempts[1].outcome === "done") recovered++;
  }
} finally {
  globalThis.fetch = original;
}
assert.equal(calls, 200);
assert.equal(recovered, 100);
console.log("四类可恢复模拟故障各 25 次，备用模型始终成功，恢复", recovered, "/ 100，共", calls, "次模拟请求");
