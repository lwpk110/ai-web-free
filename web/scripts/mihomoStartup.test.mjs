import assert from "node:assert/strict";
import test from "node:test";
import {
  fetchMihomoStatus,
  saveMihomoExecutablePath,
  selectMihomoDeployment,
  startMihomo,
} from "../src/api/client.ts";
import {
  formatMihomoDiagnostic,
  getMihomoStartControlState,
  saveAndWaitForMihomo,
  waitForMihomo,
} from "../src/lib/mihomoStartup.ts";

const starting = { launch: { state: "starting" } };

test("an empty Vite proxy error retains the HTTP status", async (t) => {
  t.mock.method(globalThis, "fetch", async () => new Response(null, { status: 500 }));
  await assert.rejects(fetchMihomoStatus(), /检测 Mihomo 状态.*失败.*HTTP 500/);
  await assert.rejects(startMihomo("candidate"), /启动 Mihomo.*失败.*HTTP 500/);
});

test("starts with only the selected ID and waits for observed controller readiness", async (t) => {
  let probes = 0;
  t.mock.method(globalThis, "fetch", async (url, init) => {
    if (url.endsWith("/start")) {
      assert.equal(init.method, "POST");
      assert.deepEqual(JSON.parse(init.body), { id: "candidate" });
      return Response.json(starting);
    }
    probes++;
    return Response.json({ ...starting, mihomo: { reachable: probes === 2 } });
  });
  const observed = [];
  await waitForMihomo("candidate", AbortSignal.timeout(3_000), (res) => observed.push(res.mihomo.reachable));
  assert.deepEqual(observed, [false, true]);
});

test("surfaces launch failure even in a successful HTTP status response", async (t) => {
  t.mock.method(globalThis, "fetch", async (url) => Response.json(url.endsWith("/start")
    ? starting : { mihomo: { reachable: false }, launch: { state: "failed", message: "进程提前退出" } }));
  await assert.rejects(waitForMihomo("candidate", AbortSignal.timeout(1_000), () => {}), /进程提前退出/);
});

test("the launch deadline aborts a hung status request", async (t) => {
  t.mock.method(globalThis, "fetch", async (url, { signal }) => {
    if (url.endsWith("/start")) return Response.json(starting);
    return new Promise((_, reject) => signal.addEventListener("abort", () => reject(signal.reason), { once: true }));
  });
  const abort = new AbortController();
  const waiting = waitForMihomo("candidate", abort.signal, () => assert.fail("unexpected status"));
  setTimeout(() => abort.abort(new DOMException("timeout", "TimeoutError")), 20);
  await assert.rejects(waiting, { name: "TimeoutError" });
});

test("saveMihomoExecutablePath sends path to selection endpoint and surfaces validation errors", async (t) => {
  const customPath = "D:\\programs\\clash verge\\verge-mihomo.exe";
  t.mock.method(globalThis, "fetch", async (url, init) => {
    assert.ok(url.endsWith("/proxies/mihomo/selection"));
    assert.equal(init.method, "PUT");
    const parsed = JSON.parse(init.body);
    if (parsed.path === customPath) {
      return Response.json({
        ok: true,
        launch: {
          state: "not_running",
          supported: true,
          executable: customPath,
          custom_path: customPath,
          selected_id: "abc",
          can_start: true,
          can_select: true,
        },
      });
    }
    return Response.json(
      { error: { message: "仅允许指定 mihomo.exe、verge-mihomo.exe 或 verge-mihomo-alpha.exe" } },
      { status: 400 },
    );
  });

  const okRes = await saveMihomoExecutablePath(customPath);
  assert.equal(okRes.ok, true);
  assert.equal(okRes.launch?.executable, customPath);

  await assert.rejects(
    saveMihomoExecutablePath("C:\\Windows\\System32\\cmd.exe"),
    /HTTP 400.*仅允许指定 mihomo\.exe/,
  );
});

test("selectMihomoDeployment sends candidate id to selection endpoint", async (t) => {
  t.mock.method(globalThis, "fetch", async (url, init) => {
    assert.ok(url.endsWith("/proxies/mihomo/selection"));
    assert.equal(init.method, "PUT");
    assert.deepEqual(JSON.parse(init.body), { id: "cand-1" });
    return Response.json({ ok: true });
  });
  const res = await selectMihomoDeployment("cand-1");
  assert.equal(res.ok, true);
});

test("mihomo status, custom path, selection, and start work without ADMIN_TOKEN header", async (t) => {
  const customPath = "D:\\programs\\clash verge\\verge-mihomo.exe";
  const seenHeaders = [];
  let statusCalls = 0;

  t.mock.method(globalThis, "fetch", async (url, init) => {
    const headers = new Headers(init?.headers);
    seenHeaders.push(headers.get("X-Admin-Token"));
    if (url.endsWith("/proxies/mihomo/status")) {
      statusCalls += 1;
      return Response.json({
        mihomo: {
          reachable: statusCalls >= 2,
          api_url: "http://127.0.0.1:9090",
          config_exists: true,
          config_path: "D:\\ai-web-free\\data\\mihomo.yaml",
          checked_at: "2026-12-13T12:00:00Z",
        },
        launch: {
          state: statusCalls >= 2 ? "controller_ready" : "not_running",
          supported: true,
          executable: customPath,
          custom_path: customPath,
          candidates: [{ id: "cand-custom", path: customPath, source: "custom" }],
          selected_id: "cand-custom",
          can_select: statusCalls < 2,
          can_start: statusCalls < 2,
          checked_at: "2026-12-13T12:00:00Z",
        },
      });
    }
    if (url.endsWith("/proxies/mihomo/selection")) {
      const parsed = JSON.parse(init.body);
      if (parsed.path) {
        return Response.json({
          ok: true,
          launch: {
            state: "not_running",
            supported: true,
            executable: parsed.path,
            custom_path: parsed.path,
            candidates: [{ id: "cand-custom", path: parsed.path, source: "custom" }],
            selected_id: "cand-custom",
            can_select: true,
            can_start: true,
            checked_at: "2026-12-13T12:00:00Z",
          },
        });
      }
      return Response.json({ ok: true });
    }
    if (url.endsWith("/proxies/mihomo/start")) {
      return Response.json({ launch: { state: "starting", supported: true } });
    }
    throw new Error(`unexpected url: ${url}`);
  });

  const st = await fetchMihomoStatus();
  assert.equal(st.launch?.supported, true);
  assert.equal(st.launch?.can_select, true);
  assert.equal(st.launch?.can_start, true);

  const saved = await saveMihomoExecutablePath(customPath);
  assert.equal(saved.ok, true);
  assert.equal(saved.launch?.custom_path, customPath);

  const selected = await selectMihomoDeployment("cand-custom");
  assert.equal(selected.ok, true);

  await waitForMihomo("cand-custom", AbortSignal.timeout(3_000), () => {});
  assert.ok(seenHeaders.length >= 4);
  assert.ok(seenHeaders.every((h) => h === null), `expected no X-Admin-Token header, got ${JSON.stringify(seenHeaders)}`);
});

test("saveAndWaitForMihomo auto-saves an entered custom path before launching by ID", async (t) => {
  const customPath = "D:\\programs\\clash verge\\verge-mihomo.exe";
  const calls = [];

  t.mock.method(globalThis, "fetch", async (url, init) => {
    calls.push({ url, method: init?.method || "GET", body: init?.body ? JSON.parse(init.body) : null });
    if (url.endsWith("/proxies/mihomo/selection")) {
      return Response.json({
        ok: true,
        launch: {
          state: "not_running",
          supported: true,
          executable: customPath,
          custom_path: customPath,
          candidates: [{ id: "cand-saved", path: customPath, source: "custom" }],
          selected_id: "cand-saved",
          can_select: true,
          can_start: true,
          checked_at: "2026-12-13T12:00:00Z",
        },
      });
    }
    if (url.endsWith("/proxies/mihomo/start")) {
      assert.deepEqual(JSON.parse(init.body), { id: "cand-saved" });
      return Response.json({ launch: { state: "starting", supported: true } });
    }
    if (url.endsWith("/proxies/mihomo/status")) {
      return Response.json({
        mihomo: { reachable: true, api_url: "http://127.0.0.1:19090", version: "v1.19.33", config_exists: true },
        launch: { state: "controller_ready", supported: true, selected_id: "cand-saved", can_start: false, can_select: false },
      });
    }
    throw new Error(`unexpected url: ${url}`);
  });

  let savedLaunch = null;
  let readyObserved = false;
  await saveAndWaitForMihomo({
    selectedDeployment: undefined,
    inputPath: customPath,
    canSelect: true,
    signal: AbortSignal.timeout(3_000),
    onSaved: (launch) => { savedLaunch = launch; },
    onStatus: (res) => { readyObserved = Boolean(res.mihomo?.reachable); },
  });

  assert.equal(savedLaunch?.selected_id, "cand-saved");
  assert.equal(readyObserved, true);
  assert.deepEqual(
    calls.map((c) => `${c.method} ${c.url.split("/").pop()}`),
    ["PUT selection", "POST start", "GET status"],
  );
});

test("getMihomoStartControlState distinguishes unsaved path, missing config, and running states", () => {
  const customPath = "D:\\programs\\clash verge\\verge-mihomo.exe";

  // 1. Config exists, no saved deployment yet, user typed path -> enabled with auto-save
  const unsavedReady = getMihomoStartControlState({
    mihomoStatus: { reachable: false, api_url: "http://127.0.0.1:9090", config_exists: true, checked_at: "" },
    mihomoLaunch: { state: "not_found", supported: true, can_select: true, can_start: false, checked_at: "" },
    selectedDeployment: undefined,
    mihomoPathInput: customPath,
    mihomoStatusError: "",
    checkingMihomo: false,
    startingMihomo: false,
    selectingMihomo: false,
  });
  assert.equal(unsavedReady.disabled, false);
  assert.equal(unsavedReady.needsSaveBeforeStart, true);

  // 2. Config missing -> disabled with clear reason even if path entered
  const missingCfg = getMihomoStartControlState({
    mihomoStatus: { reachable: false, api_url: "http://127.0.0.1:9090", config_exists: false, checked_at: "" },
    mihomoLaunch: { state: "not_found", supported: true, can_select: true, can_start: false, checked_at: "" },
    selectedDeployment: undefined,
    mihomoPathInput: customPath,
    mihomoStatusError: "",
    checkingMihomo: false,
    startingMihomo: false,
    selectingMihomo: false,
  });
  assert.equal(missingCfg.disabled, true);
  assert.match(missingCfg.reason, /配置文件尚未生成/);

  // 3. Running -> isRunning=true
  const running = getMihomoStartControlState({
    mihomoStatus: { reachable: true, api_url: "http://127.0.0.1:9090", config_exists: true, checked_at: "" },
    mihomoLaunch: { state: "controller_ready", supported: true, can_select: false, can_start: false, checked_at: "" },
    selectedDeployment: { id: "cand-1", path: customPath, source: "custom" },
    mihomoPathInput: customPath,
    mihomoStatusError: "",
    checkingMihomo: false,
    startingMihomo: false,
    selectingMihomo: false,
  });
  assert.equal(running.isRunning, true);

  // 4. Diagnostic formatter summarizes raw Windows connectex errors cleanly
  const diag = formatMihomoDiagnostic(
    '无法连接 Mihomo Controller (http://127.0.0.1:9090): Get "http://127.0.0.1:9090/version": dial tcp 127.0.0.1:9090: connectex: No connection could be made because the target machine actively refused it.',
  );
  assert.equal(diag?.summary, "本地控制器端口未监听（连接被拒绝）");
});
