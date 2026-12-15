import assert from "node:assert/strict";
import test from "node:test";
import { createServer } from "vite";
import {
  AdminUnauthorizedError,
  fetchDramaProjects,
  fetchProviderDescriptors,
  fetchVoices,
  invalidateAllAdminReadCaches,
  saveDramaProject,
  setStoredAdminToken,
} from "../src/api/client.ts";

test("供应商只合并同一轮、同一身份的读取，失败后可重新获取", async t => {
  let identity = "first";
  globalThis.window = { sessionStorage: { getItem: () => identity } };
  t.after(() => { delete globalThis.window; });
  const calls = [];
  t.mock.method(globalThis, "fetch", async (_, init) => {
    calls.push(init.headers.get("X-Admin-Token"));
    if (calls.length === 1) return new Response(null, { status: 503 });
    return Response.json({ providers: [{ id: "demo" }] });
  });
  const first = fetchProviderDescriptors();
  assert.equal(first, fetchProviderDescriptors());
  identity = "second";
  const second = fetchProviderDescriptors();
  await assert.rejects(first, /503/);
  assert.deepEqual(await second, [{ id: "demo" }]);
  identity = "first";
  assert.deepEqual(await fetchProviderDescriptors(), [{ id: "demo" }]);
  assert.deepEqual(calls, ["first", "second", "first"]);
});

test("所有意图组合的构建期提示词与按需生成的完整签名一致", async t => {
  const vite = await createServer({ optimizeDeps: { noDiscovery: true }, server: { middlewareMode: true, ws: false } });
  t.after(() => vite.close());
  const { getProgressiveOpenUISystemPrompt } = await vite.ssrLoadModule("/src/lib/openui-prompt.ts");
  const { buildOpenUIPrompt } = await vite.ssrLoadModule("/scripts/openuiPrompts.ts");
  const triggers = { ops: "诊断", charts: "图表", forms: "表单", layout: "手风琴", cards: "卡片", media: "音色" };
  for (let mask = 0; mask < 64; mask++) {
    const topics = Object.keys(triggers).filter((_, bit) => mask & (1 << bit));
    const userText = topics.map(topic => triggers[topic]).join(" ");
    assert.equal(getProgressiveOpenUISystemPrompt({ userText }), buildOpenUIPrompt(topics), userText);
  }
  assert.equal(getProgressiveOpenUISystemPrompt({ userText: "你好", openuiExplicit: true }),
    buildOpenUIPrompt(["charts", "layout"]));
});

test("短剧深链与列表同时读取，目标缺失且无本地副本时回退到列表首项", async t => {
  const vite = await createServer({ optimizeDeps: { noDiscovery: true }, server: { middlewareMode: true, ws: false } });
  t.after(() => vite.close());
  const { useDramaCanvasStore } = await vite.ssrLoadModule("/src/stores/dramaCanvasStore.ts");
  globalThis.window = {
    location: { hash: "#/prototype?project=missing" },
    localStorage: { getItem: () => "old", setItem() {} },
  };
  t.after(() => { delete globalThis.window; });
  const calls = [];
  let releaseList;
  t.mock.method(globalThis, "fetch", async url => {
    calls.push(url);
    if (url.endsWith("/projects")) return new Promise(resolve => { releaseList = resolve; });
    if (url.endsWith("/missing")) return Response.json({}, { status: 404 });
    if (url.endsWith("/available")) return Response.json({
      id: "available", updated_at: "2026-01-01", graph_json: JSON.stringify({ nodes: [{ id: "first" }] }),
    });
    return Response.json({});
  });
  const loading = useDramaCanvasStore.getState().initFromPersistence();
  assert.ok(calls.includes("/admin/api/v1/drama/projects/missing"));
  releaseList(Response.json({ data: [{ id: "available" }] }));
  await loading;
  assert.equal(useDramaCanvasStore.getState().projectId, "available");
  assert.equal(useDramaCanvasStore.getState().hydrating, false);
});

test("身份隔离读缓存在命中期间去重，401、身份切换与写操作立即失效", async t => {
  const store = new Map([["ai_web_free_admin_token", "tok-a"]]);
  globalThis.window = {
    sessionStorage: {
      getItem: k => store.get(k) ?? null,
      setItem: (k, v) => store.set(k, String(v)),
      removeItem: k => store.delete(k),
    },
    dispatchEvent: () => true,
  };
  t.after(() => {
    invalidateAllAdminReadCaches();
    delete globalThis.window;
  });

  let voiceCalls = 0;
  let projectCalls = 0;
  let force401 = false;
  t.mock.method(globalThis, "fetch", async (url, init) => {
    if (String(url).includes("/audio/voices")) {
      voiceCalls++;
      if (force401) return new Response(null, { status: 401 });
      return Response.json({ voices: [{ id: `v-${voiceCalls}` }], token: init.headers.get("X-Admin-Token") });
    }
    if (String(url).endsWith("/drama/projects")) {
      projectCalls++;
      return Response.json({ data: [{ id: `p-${projectCalls}` }] });
    }
    if (String(url).includes("/drama/projects/")) {
      return Response.json({ id: "p-new", title: "new" });
    }
    return Response.json({});
  });

  const v1 = await fetchVoices();
  const v2 = await fetchVoices();
  assert.equal(voiceCalls, 1);
  assert.deepEqual(v1, v2);

  // 切换身份后必须重新请求，不能串用旧身份缓存
  setStoredAdminToken("tok-b");
  await fetchVoices();
  assert.equal(voiceCalls, 2);

  // 写操作失效项目列表缓存
  await fetchDramaProjects();
  await fetchDramaProjects();
  assert.equal(projectCalls, 1);
  await saveDramaProject({ id: "p-new", title: "new" });
  await fetchDramaProjects();
  assert.equal(projectCalls, 2);

  // 401 清除缓存且不缓存失败
  force401 = true;
  setStoredAdminToken("tok-c");
  await assert.rejects(fetchVoices(), AdminUnauthorizedError);
  force401 = false;
  await fetchVoices();
  assert.equal(voiceCalls, 4);
});

test("Chat 会话列表一次请求同时拉取常规与归档会话", async t => {
  const vite = await createServer({ optimizeDeps: { noDiscovery: true }, server: { middlewareMode: true, ws: false } });
  t.after(() => vite.close());
  const { createBackendThreadListAdapter } = await vite.ssrLoadModule("/src/lib/chat/threadAdapters.ts");
  const urls = [];
  t.mock.method(globalThis, "fetch", async url => {
    urls.push(String(url));
    return Response.json({
      conversations: [
        { id: "c1", title: "常规", is_archived: false, updated_at: "2026-01-01T00:00:00Z" },
        { id: "c2", title: "归档", is_archived: true, updated_at: "2026-01-01T00:00:00Z" },
      ],
      total: 2,
      page: 1,
      limit: 100,
    });
  });

  const adapter = createBackendThreadListAdapter({ getDefaultModel: () => "auto" });
  const res = await adapter.list();
  assert.equal(urls.length, 1);
  assert.match(urls[0], /archived=all/);
  assert.deepEqual(res.threads.map(x => [x.remoteId, x.status]), [["c1", "regular"], ["c2", "archived"]]);
});
