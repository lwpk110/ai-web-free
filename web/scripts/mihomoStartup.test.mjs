import assert from "node:assert/strict";
import test from "node:test";
import {
  fetchMihomoStatus,
  saveMihomoExecutablePath,
  selectMihomoDeployment,
  startMihomo,
} from "../src/api/client.ts";
import { waitForMihomo } from "../src/lib/mihomoStartup.ts";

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
