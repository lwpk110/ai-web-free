import test from "node:test";
import assert from "node:assert/strict";

import {
  AdminUnauthorizedError,
  editImageWithReferences,
  fetchAdminModelsCatalog,
  generateImage,
} from "../src/api/client.ts";

function installMockBrowser(adminToken = "") {
  const events = [];
  const storage = new Map();
  if (adminToken) {
    storage.set("ai_web_free_admin_token", adminToken);
  }
  globalThis.window = {
    sessionStorage: {
      getItem: (k) => storage.get(k) ?? null,
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    dispatchEvent: (ev) => {
      events.push(ev?.type || String(ev));
      return true;
    },
  };
  return { events };
}

test("generateImage uses admin direct route without apiKey and forwards X-Admin-Token", async () => {
  installMockBrowser("adm-secret");
  const calls = [];
  globalThis.fetch = async (url, init) => {
    calls.push({ url, headers: new Headers(init?.headers) });
    return new Response(JSON.stringify({ data: [{ url: "/storage/images/test.png" }] }), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  };

  const res = await generateImage({
    prompt: "sunset",
    model: "gpt-image-2.5",
    size: "1024x1024",
    quality: "hd",
  });

  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, "/admin/api/v1/images/generations");
  assert.equal(calls[0].headers.get("X-Admin-Token"), "adm-secret");
  assert.equal(calls[0].headers.get("Authorization"), null);
  assert.equal(res.data[0].url, "/storage/images/test.png");
});

test("generateImage dispatches admin-unauthorized and throws AdminUnauthorizedError on admin 401", async () => {
  const { events } = installMockBrowser("");
  globalThis.fetch = async () =>
    new Response(JSON.stringify({ error: { code: "admin_unauthorized" } }), {
      status: 401,
      headers: { "Content-Type": "application/json" },
    });

  await assert.rejects(
    () =>
      generateImage({
        prompt: "sunset",
        model: "gpt-image-2.5",
        size: "1024x1024",
        quality: "hd",
      }),
    AdminUnauthorizedError
  );
  assert.deepEqual(events, ["admin-unauthorized"]);
});

test("generateImage uses /v1/images/generations with Bearer key when apiKey is set and clarifies 401", async () => {
  installMockBrowser("adm-secret");
  const calls = [];
  globalThis.fetch = async (url, init) => {
    calls.push({ url, headers: new Headers(init?.headers) });
    return new Response(JSON.stringify({ error: "Unauthorized" }), {
      status: 401,
      headers: { "Content-Type": "application/json" },
    });
  };

  await assert.rejects(
    () =>
      generateImage({
        prompt: "sunset",
        model: "gpt-image-2.5",
        size: "1024x1024",
        quality: "hd",
        apiKey: "  wrong-key  ",
      }),
    (err) => {
      assert.match(err.message, /Unauthorized/);
      assert.match(err.message, /自定义网关 API Key/);
      return true;
    }
  );
  assert.equal(calls[0].url, "/v1/images/generations");
  assert.equal(calls[0].headers.get("Authorization"), "Bearer wrong-key");
  assert.equal(calls[0].headers.get("X-Admin-Token"), null);
});

test("editImageWithReferences switches between admin direct route and /v1/images/edits by apiKey", async () => {
  installMockBrowser("adm-secret");
  const calls = [];
  globalThis.fetch = async (url, init) => {
    calls.push({ url, headers: new Headers(init?.headers), body: init?.body });
    return new Response(JSON.stringify({ data: [{ b64_json: "AAAA" }] }), {
      status: 200,
      headers: { "Content-Type": "application/json" },
    });
  };

  const file = new File(["png"], "ref.png", { type: "image/png" });
  await editImageWithReferences({
    prompt: "edit",
    model: "gpt-image-2.5",
    size: "1024x1024",
    files: [file],
  });
  await editImageWithReferences({
    prompt: "edit",
    model: "gpt-image-2.5",
    size: "1024x1024",
    files: [file],
    apiKey: "sk-gw-test",
  });

  assert.equal(calls.length, 2);
  assert.equal(calls[0].url, "/admin/api/v1/images/edits");
  assert.equal(calls[0].headers.get("X-Admin-Token"), "adm-secret");
  assert.equal(calls[0].headers.get("Authorization"), null);
  assert.equal(calls[1].url, "/v1/images/edits");
  assert.equal(calls[1].headers.get("Authorization"), "Bearer sk-gw-test");
});

test("fetchAdminModelsCatalog clarifies 401 when custom apiKey fails", async () => {
  installMockBrowser("");
  globalThis.fetch = async (url) => {
    assert.equal(url, "/v1/models?use_cache=true");
    return new Response(JSON.stringify({ error: "Unauthorized" }), {
      status: 401,
      headers: { "Content-Type": "application/json" },
    });
  };

  await assert.rejects(
    () => fetchAdminModelsCatalog({ apiKey: "bad-key" }),
    /自定义网关 API Key/
  );
});
