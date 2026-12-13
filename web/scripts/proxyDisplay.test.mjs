import assert from "node:assert/strict";
import test from "node:test";
import {
  describeMultiportRange,
  explainProxyError,
  getProxyVisualState,
  getSummaryHealthy,
  isMihomoUnreachable,
  PROXY_STATE_LABEL,
} from "../src/lib/proxyDisplay.ts";

const baseNode = {
  url: "http://127.0.0.1:20001",
  status: "active",
  enabled: true,
  latency_ms: 0,
  consecutive_errors: 0,
  total_failures: 0,
  bound_accounts: 0,
};

// 与线上观测一致的原始错误
const REFUSED_WINDOWS =
  "proxy dial failed: dial tcp 127.0.0.1:20001: connectex: No connection could be made because the target machine actively refused it.";
const REFUSED_LINUX = "proxy dial failed: dial tcp 127.0.0.1:20001: connect: connection refused";
const UPSTREAM_EOF =
  'upstream reachability failed: Get "https://chatgpt.com/cdn-cgi/trace": unexpected EOF';

test("a never-probed active node is unchecked, not healthy", () => {
  assert.equal(getProxyVisualState({ ...baseNode, health: "unchecked" }), "unchecked");
  assert.equal(getProxyVisualState({ ...baseNode, health: "unchecked", last_checked: undefined }), "unchecked");
});

test("an active node whose last probe failed is reported as failed", () => {
  // vps 下手动测活被拒：status 仍为 active，但存在 last_error
  assert.equal(
    getProxyVisualState({ ...baseNode, health: "failed", last_error: REFUSED_WINDOWS }),
    "failed"
  );
  // home 下未达熔断阈值的失败：有 last_checked、有 last_error、consecutive_errors = 0
  assert.equal(
    getProxyVisualState({
      ...baseNode,
      health: "failed",
      last_checked: "2026-12-13T00:00:00+08:00",
      last_error: UPSTREAM_EOF,
      total_failures: 3,
    }),
    "failed"
  );
});

test("only an enabled, non-cooling, probe-passed node is healthy", () => {
  assert.equal(getProxyVisualState({ ...baseNode, health: "healthy", latency_ms: 88 }), "healthy");
  assert.equal(getProxyVisualState({ ...baseNode, status: "cooling", health: "healthy" }), "cooling");
  assert.equal(getProxyVisualState({ ...baseNode, status: "disabled", health: "healthy" }), "disabled");
  assert.equal(getProxyVisualState({ ...baseNode, enabled: false, health: "healthy" }), "disabled");
  assert.equal(getProxyVisualState({ ...baseNode, status: "cooling", health: "failed" }), "cooling");
});

test("visual state falls back to probe fields when the backend omits health", () => {
  assert.equal(getProxyVisualState({ ...baseNode }), "unchecked");
  assert.equal(
    getProxyVisualState({ ...baseNode, last_checked: "2026-12-13T00:00:00Z", last_error: "boom" }),
    "failed"
  );
  assert.equal(
    getProxyVisualState({ ...baseNode, last_checked: "2026-12-13T00:00:00Z", latency_ms: 50 }),
    "healthy"
  );
});

test("the five visual states carry five distinct labels", () => {
  const labels = Object.values(PROXY_STATE_LABEL);
  assert.equal(labels.length, 5);
  assert.equal(new Set(labels).size, 5);
  assert.equal(PROXY_STATE_LABEL.healthy, "在线可用");
  assert.equal(PROXY_STATE_LABEL.unchecked, "未检测");
  assert.equal(PROXY_STATE_LABEL.failed, "测活异常");
});

test("a refused proxy dial is explained as a local port that is not listening", () => {
  for (const raw of [REFUSED_WINDOWS, REFUSED_LINUX, "proxy dial failed: dial tcp 10.0.0.1:1: dial tcp: ECONNREFUSED"]) {
    const explained = explainProxyError(raw);
    assert.equal(explained.kind, "refused", raw);
    assert.match(explained.hint, /本地代理端口未监听/);
    assert.match(explained.hint, /Mihomo/);
  }
});

test("other probe failures get their own cause and unknown ones get none", () => {
  const eofExplained = explainProxyError(UPSTREAM_EOF);
  assert.equal(eofExplained.kind, "upstream");
  assert.match(eofExplained.hint, /EOF/);
  assert.match(eofExplained.hint, /TUN/);
  const plainUpstream = explainProxyError('upstream reachability failed: Get "https://chatgpt.com/cdn-cgi/trace": context deadline exceeded');
  assert.equal(plainUpstream.kind, "upstream");
  assert.match(plainUpstream.hint, /出口不可用或网络受限/);
  assert.equal(explainProxyError("upstream WAF/Cloudflare blocked (HTTP 403)").kind, "waf");
  assert.equal(explainProxyError('invalid proxy url: "not-a-url"').kind, "invalid_url");
  assert.equal(explainProxyError("proxy dial failed: dial tcp 1.2.3.4:1: i/o timeout").kind, "dial_timeout");
  assert.equal(explainProxyError("something unrecognised").hint, "");
  assert.deepEqual(explainProxyError(""), { kind: "", hint: "" });
});

test("summary healthy count prefers the probe-based figure and falls back to active", () => {
  assert.equal(getSummaryHealthy({ total: 3, active: 3, cooling: 0, healthy: 1 }), 1);
  assert.equal(getSummaryHealthy({ total: 3, active: 3, cooling: 0 }), 3);
  assert.equal(getSummaryHealthy(undefined), 0);
});

test("Mihomo counts as down only once a check reports it unreachable", () => {
  assert.equal(isMihomoUnreachable(null), false);
  assert.equal(isMihomoUnreachable({ reachable: true }), false);
  assert.equal(isMihomoUnreachable({ reachable: false }), true);
});

test("multiport listen range summarises the clash node ports", () => {
  const clash = [20003, 20001, 20020].map((port) => ({
    ...baseNode,
    url: `http://127.0.0.1:${port}`,
    port,
    source: "clash_sub",
  }));
  assert.equal(describeMultiportRange(clash), "127.0.0.1:20001..20020");
  assert.equal(describeMultiportRange([clash[1]]), "127.0.0.1:20001");
  assert.equal(describeMultiportRange([{ ...baseNode, url: "http://proxy.example" }]), "");
  assert.equal(describeMultiportRange([]), "");
});
