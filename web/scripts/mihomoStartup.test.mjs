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
