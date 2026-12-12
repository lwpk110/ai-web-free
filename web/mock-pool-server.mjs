import http from "node:http";

const now = new Date().toISOString();
const names = { chatgpt: "ChatGPT Web", meta_muse: "Muse", gemini: "Gemini", grok: "Grok" };
const ids = Object.keys(names);
const poolStats = { total: 3, active: 2, pending: 0, expired: 0, rate_limited: 1, image_limited: 1, disabled: 0, banned: 0, standby: 0, free_count: 0, noauth_count: 0, puid_count: 3, temp_count: 0, total_calls: 428, failed_calls: 12 };
const providers = ids.map((id) => ({ descriptor: { id, name: names[id], vendor: names[id], status: "enabled", version: "v1", description: "脱敏演示渠道数据，用于界面检查。", supported_account_types: ["cookie"], credential_formats: ["cookie"], capabilities: ["chat"], tags: [] }, stats: poolStats }));
const accounts = {
  chatgpt: [
    { id: "demo-cg-01", email: "operator.one@example.test", account_name: "Operator One", type: "cookie", status: "active", remark: "高优先级轮换", proxy: "proxy-eu.example.test:8443", remaining_days: 8.3, total_calls: 204, failed_calls: 3 },
    { id: "demo-cg-02", email: "operator.two@example.test", account_name: "Operator Two", type: "free", status: "rate_limited", remark: "等待冷却", proxy: "proxy-us.example.test:8443", remaining_days: 3.2, total_calls: 181, failed_calls: 8, cooldown_until: new Date(Date.now() + 3600000).toISOString() },
    { id: "demo-cg-03", email: "operator.three@example.test", account_name: "Operator Three", type: "cookie", status: "active", remark: "夜间可用", proxy: "proxy-ap.example.test:8443", remaining_days: 5.1, total_calls: 43, failed_calls: 1 },
  ],
  meta_muse: [
    { id: "demo-muse-01", email: "muse-101@meta.local", account_name: "Studio Operator 101", external_user_id: "demo-uid-101", type: "cookie", status: "active", remark: "主创作账号", proxy: "proxy-eu.example.test:8443", total_calls: 54, failed_calls: 1, has_session_token: true },
    { id: "demo-muse-02", email: "muse-102@meta.local", account_name: "Studio Operator 102", external_user_id: "demo-uid-102", type: "cookie", status: "standby", remark: "备用工作区", proxy: "proxy-ap.example.test:8443", total_calls: 5, failed_calls: 0, has_session_token: true },
    { id: "demo-muse-03", email: "muse-103@meta.local", account_name: "Studio Operator 103", external_user_id: "demo-uid-103", type: "cookie", status: "active", remark: "等待验证", proxy: "proxy-us.example.test:8443", total_calls: 12, failed_calls: 2, has_session_token: true },
  ],
  gemini: [
    { id: "demo-gem-01", email: "gemini-201@google.local", account_name: "Gemini Operator 201", external_user_id: "demo-uid-201", type: "cookie", status: "active", remark: "Flow 已验证", proxy: "proxy-us.example.test:8443", total_calls: 61, failed_calls: 2, remaining_days: 6, profile_meta: "{}", has_session_token: true },
    { id: "demo-gem-02", email: "operator.gemini@example.test", account_name: "Gemini Operator 202", type: "cookie", status: "rate_limited", remark: "限流观察", proxy: "proxy-ap.example.test:8443", total_calls: 21, failed_calls: 4, profile_meta: "{}", has_session_token: true },
  ],
  grok: [
    { id: "demo-grok-01", email: "grok-301@example.test", account_name: "Grok Operator 301", type: "sso_cookie", status: "active", remark: "主池", proxy: "proxy-us.example.test:8443", total_calls: 18, failed_calls: 1, has_refresh_token: true },
    { id: "demo-grok-02", email: "grok-302@example.test", account_name: "Grok Operator 302", type: "sso_cookie", status: "banned", remark: "需人工复核", proxy: "proxy-eu.example.test:8443", total_calls: 7, failed_calls: 5, has_refresh_token: true },
  ],
};
const channels = [
  { id: "demo-channel-muse", provider_id: "meta_muse", channel_name: "Muse Free Pool", auth_type: "cookie", credential: "", status: "active", is_free_tier: true, capabilities: "video", description: "脱敏演示渠道，可切换到 Muse 账号池", created_at: now, updated_at: now },
  { id: "demo-channel-gemini", provider_id: "gemini", channel_name: "Gemini Flow", auth_type: "cookie", credential: "", status: "active", is_free_tier: true, capabilities: "image,video", description: "脱敏演示渠道，可切换到 Gemini 账号池", created_at: now, updated_at: now },
  { id: "demo-channel-grok", provider_id: "grok", channel_name: "Grok SSO", auth_type: "cookie", credential: "", status: "pending", is_free_tier: false, capabilities: "chat", description: "演示待配置状态", created_at: now, updated_at: now },
];

function json(res, body) {
  res.writeHead(200, { "content-type": "application/json", "access-control-allow-origin": "*" });
  res.end(JSON.stringify(body));
}

const server = http.createServer((req, res) => {
  const url = new URL(req.url, "http://127.0.0.1");
  if (req.method === "OPTIONS") {
    res.writeHead(204, { "access-control-allow-origin": "*", "access-control-allow-methods": "GET,POST,OPTIONS", "access-control-allow-headers": "content-type,x-admin-token" });
    return res.end();
  }
  if (url.pathname.endsWith("/auth/status")) return json(res, { auth_required: false, unlocked: true });
  if (url.pathname.endsWith("/overview")) return json(res, { service: "ai-web-free-demo", version: "demo", uptime_seconds: 0, started_at: now, auth_enabled: false, admin_auth_required: false, external_token_enabled: false, stream_mode: true, proxies_count: 0, proxies: [], providers });
  if (url.pathname.endsWith("/providers/channels")) return json(res, { channels, total: channels.length });
  if (url.pathname.endsWith("/proxies")) return json(res, { nodes: [], total: 0, active: 0, cooling: 0 });
  const match = url.pathname.match(/\/providers\/([^/]+)\/accounts(?:\/([^/]+))?(?:\/([^/]+))?/);
  if (match) {
    const [, provider, accountId, action] = match;
    if (req.method === "POST" && accountId && action === "action") {
      let body = "";
      req.on("data", (chunk) => { body += chunk; });
      req.on("end", () => {
        const payload = JSON.parse(body || "{}");
        if (payload.action === "update_remark") {
          const account = (accounts[provider] || []).find((item) => item.id === accountId);
          if (account) account.remark = payload.remark || "";
        }
        json(res, { ok: true, result: { message: "已保存演示数据" } });
      });
      return;
    }
    const rows = (accounts[provider] || [])
      .filter((item) => !url.searchParams.get("status") || item.status === url.searchParams.get("status"))
      .filter((item) => !url.searchParams.get("type") || item.type === url.searchParams.get("type"));
    return json(res, { provider, accounts: rows, stats: { ...poolStats, total: (accounts[provider] || []).length }, login_task: null, probe_task: null, bulk_task: null, kami_worker: null });
  }
  return json(res, {});
});

server.listen(18181, "127.0.0.1", () => console.log("mock API ready on 18181"));
