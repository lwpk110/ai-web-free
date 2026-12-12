import test from "node:test";
import assert from "node:assert/strict";

import {
  archiveMuseBinding,
  confirmMuseChat,
  createMuseSideChat,
  fetchMuseChatBindings,
  fetchMuseWorkspaceFiles,
  rolloverMuseBinding,
  sendMuseChatMessage,
  submitVideo,
  syncMuseWorkspaceAssets,
} from "../src/api/client.ts";
import { parseStudioHashParams } from "../src/components/studio/batchGrouping.ts";
import {
  computeMasterCapacity,
  describeMuseProtocolMode,
  formatMuseSessionRoleLabel,
  groupMuseWorkspaceFiles,
  isMuseBindingReadOnly,
  normalizeMuseWorkspaceDir,
  resolveActiveMuseBinding,
  resolveMuseScopeContext,
  resolveMuseVideoPreviewUrl,
  sanitizeMuseWorkspaceSegment,
  toSandboxWorkspaceUri,
} from "../src/lib/museWorkspace.ts";

function installMockBrowser(adminToken = "adm-test") {
  const storage = new Map();
  if (adminToken) storage.set("ai_web_free_admin_token", adminToken);
  globalThis.window = {
    sessionStorage: {
      getItem: (k) => storage.get(k) ?? null,
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    dispatchEvent: () => true,
  };
}

test("sanitizeMuseWorkspaceSegment & normalizeMuseWorkspaceDir prevent traversal and match Go rules", () => {
  assert.equal(sanitizeMuseWorkspaceSegment("  ep 01 / ../bad  ", "fallback"), "ep_01___bad");
  assert.equal(sanitizeMuseWorkspaceSegment("a..b", "fallback"), "a_b");
  assert.equal(sanitizeMuseWorkspaceSegment("...", "fallback"), "fallback");
  assert.equal(sanitizeMuseWorkspaceSegment("x".repeat(80), "fallback").length, 64);

  assert.equal(
    normalizeMuseWorkspaceDir("sandbox://workspace/drama/s1/ep01/"),
    "/workspace/drama/s1/ep01",
  );
  assert.equal(
    normalizeMuseWorkspaceDir("/home/hatch/workspace/studio/b_123"),
    "/workspace/studio/b_123",
  );
  assert.equal(normalizeMuseWorkspaceDir("/workspace/../etc/passwd"), "");
  assert.equal(toSandboxWorkspaceUri("/workspace/drama/s1/ep01"), "sandbox://workspace/drama/s1/ep01");
});

test("resolveMuseScopeContext resolves drama_episode, studio_batch, studio_task, and null consistently", () => {
  const dramaExplicit = resolveMuseScopeContext({
    scopeType: "drama_episode",
    seriesId: "cyber_01",
    projectId: "proj-1",
    projectTitle: "赛博霓虹",
    episodeNumber: 3,
    shotId: "shot-5",
    shotIndex: 5,
  });
  assert.ok(dramaExplicit);
  assert.equal(dramaExplicit.scopeKey, "drama:cyber_01:ep03");
  assert.equal(dramaExplicit.workspaceDir, "/workspace/drama/cyber_01/ep03");
  assert.equal(dramaExplicit.sandboxDir, "sandbox://workspace/drama/cyber_01/ep03");
  assert.equal(dramaExplicit.shotId, "shot-5");

  // Single-episode project without seriesId falls back to proj_{projectId}
  const dramaFallback = resolveMuseScopeContext({
    projectId: "drama_abc",
    shotId: "shot-1",
  });
  assert.ok(dramaFallback);
  assert.equal(dramaFallback.scopeType, "drama_episode");
  assert.equal(dramaFallback.scopeKey, "drama:proj_drama_abc:drama_abc");

  // Studio batch
  const batchScope = resolveMuseScopeContext({ batchId: "b_9988aabb" });
  assert.ok(batchScope);
  assert.equal(batchScope.scopeType, "studio_batch");
  assert.equal(batchScope.scopeKey, "studio:batch:b_9988aabb");
  assert.equal(batchScope.workspaceDir, "/workspace/studio/b_9988aabb");

  // Studio task from anchorTask
  const taskScope = resolveMuseScopeContext(null, {
    task_id: "vtask_2",
    root_task_id: "vtask_1",
    provider: "meta_muse",
    model: "muse-video",
    prompt: "ocean waves",
    duration: 5,
    status: "SUCCEEDED",
    progress: 100,
    created_at: "2026-12-12T00:00:00Z",
  });
  assert.ok(taskScope);
  assert.equal(taskScope.scopeType, "studio_task");
  assert.equal(taskScope.scopeKey, "studio:task:vtask_1");
  assert.equal(taskScope.workspaceDir, "/workspace/studio/vtask_1");

  // No scope signals -> null
  assert.equal(resolveMuseScopeContext(null, null), null);
});

test("groupMuseWorkspaceFiles orders manifest, refs, finals, shots, takes, other and skips dirs", () => {
  const groups = groupMuseWorkspaceFiles([
    { path: "/workspace/drama/s1/ep01/shots", sandbox_uri: "sandbox://workspace/drama/s1/ep01/shots", name: "shots", group: "shots", is_dir: true, synced: true },
    { path: "/workspace/drama/s1/ep01/shots/s1.mp4", sandbox_uri: "sandbox://workspace/drama/s1/ep01/shots/s1.mp4", name: "s1.mp4", group: "shots", synced: true },
    { path: "/workspace/drama/s1/ep01/finals/s1_final.mp4", sandbox_uri: "sandbox://workspace/drama/s1/ep01/finals/s1_final.mp4", name: "s1_final.mp4", group: "finals", synced: true },
    { path: "/workspace/drama/s1/ep01/manifest.md", sandbox_uri: "sandbox://workspace/drama/s1/ep01/manifest.md", name: "manifest.md", group: "manifest", synced: true },
    { path: "/workspace/drama/s1/ep01/refs/char_a.png", sandbox_uri: "sandbox://workspace/drama/s1/ep01/refs/char_a.png", name: "char_a.png", group: "refs", synced: false },
    { path: "/workspace/drama/s1/ep01/misc.txt", sandbox_uri: "sandbox://workspace/drama/s1/ep01/misc.txt", name: "misc.txt", group: "unknown", synced: false },
  ]);

  assert.deepEqual(
    groups.map((g) => g.group),
    ["manifest", "refs", "finals", "shots", "other"],
  );
  assert.equal(groups[1].files[0].synced, false);
});

test("resolveActiveMuseBinding, isMuseBindingReadOnly, computeMasterCapacity, describeMuseProtocolMode", () => {
  const master = {
    id: "msb_master_2",
    scope_type: "drama_episode",
    scope_key: "drama:s1:ep01",
    role: "master",
    protocol_mode: "degraded_thread",
    status: "active",
    account_id: "acc1",
    upstream_session_id: "sess_m2",
    workspace_dir: "/workspace/drama/s1/ep01",
    manifest_version: 3,
    generation: 2,
    message_count: 32,
    shot_count: 9,
    last_seq: 96,
    created_at: "2026-12-12T00:00:00Z",
    updated_at: "2026-12-12T00:00:00Z",
  };
  const archivedSide = {
    ...master,
    id: "msb_side_1",
    role: "sidechat",
    shot_id: "shot-1",
    status: "archived",
    upstream_session_id: "sess_s1",
    generation: 1,
    message_count: 6,
  };
  const activeSide = {
    ...master,
    id: "msb_side_2",
    role: "sidechat",
    shot_id: "shot-2",
    status: "active",
    upstream_session_id: "sess_s2",
    generation: 1,
    message_count: 4,
  };
  const resp = {
    ok: true,
    provider: "meta_muse",
    account_id: "acc1",
    scope_key: "drama:s1:ep01",
    workspace_dir: "/workspace/drama/s1/ep01",
    master,
    rollover_chain: [master],
    sidechats: [archivedSide, activeSide],
    protocol_mode: "degraded_thread",
    protocol_level: "L2",
    manifest_version: 3,
    rollover_config: {
      max_messages: 40,
      max_seq: 120,
      max_shots: 12,
      max_age_days: 7,
      sidechat_max_turns_hint: 10,
      sidechat_max_messages_hint: 24,
    },
  };

  assert.equal(resolveActiveMuseBinding(resp, { preferredBindingId: "msb_side_1" })?.id, "msb_side_1");
  assert.equal(resolveActiveMuseBinding(resp, { selectedSessionId: "sess_m2" })?.id, "msb_master_2");
  assert.equal(resolveActiveMuseBinding(resp, { shotId: "shot-2" })?.id, "msb_side_2");

  assert.equal(isMuseBindingReadOnly(archivedSide, null), true);
  assert.equal(isMuseBindingReadOnly(activeSide, null), false);
  assert.equal(
    isMuseBindingReadOnly(activeSide, {
      session_id: "sess_s2",
      title: "x",
      is_primary: false,
      is_thread: true,
      can_send_messages: false,
    }),
    true,
  );

  const cap = computeMasterCapacity(master, resp.rollover_config);
  assert.ok(cap);
  assert.equal(cap.percent, 80);
  assert.equal(cap.nearLimit, true);
  assert.match(cap.summaryText, /32\/40 条/);
  assert.match(cap.summaryText, /9\/12 镜/);

  assert.equal(describeMuseProtocolMode("native_sidechat", "L1").isDegraded, false);
  assert.equal(describeMuseProtocolMode("degraded_thread", "L2").label, "独立线程模式");
  assert.equal(describeMuseProtocolMode("degraded_thread", "L3").level, "L3");
  assert.equal(describeMuseProtocolMode("legacy_primary", "L4").level, "L4");
  assert.equal(formatMuseSessionRoleLabel("sidechat"), "旁聊隔离");
});

test("resolveMuseVideoPreviewUrl enforces local -> qiniu -> Muse remote priority", () => {
  assert.deepEqual(
    resolveMuseVideoPreviewUrl({
      local_url: "/v1/videos/files/v1.mp4",
      storage_url: "https://cdn.qiniu.example/v1.mp4",
      original_url: "https://muse.ai/remote.mp4",
      source: "local",
    }),
    { playableUrl: "/v1/videos/files/v1.mp4", tier: "local" },
  );

  assert.deepEqual(
    resolveMuseVideoPreviewUrl({
      storage_url: "https://cdn.qiniu.example/v1.mp4",
      original_url: "https://muse.ai/remote.mp4",
    }),
    { playableUrl: "https://cdn.qiniu.example/v1.mp4", tier: "qiniu" },
  );

  assert.deepEqual(
    resolveMuseVideoPreviewUrl({
      original_url: "https://muse.ai/remote.mp4",
      path: "sandbox://workspace/drama/s1/ep01/finals/s1.mp4",
    }),
    { playableUrl: "", tier: "unmaterialized" },
  );
});

test("parseStudioHashParams parses series, episode, and shot_id alongside existing params", () => {
  const parsed = parseStudioHashParams(
    "#/video?project=proj_9&series=ser_A&episode=ep02&shot_id=shot-4&shot=4&role=女主&work=vtask_7",
  );
  assert.equal(parsed.projectId, "proj_9");
  assert.equal(parsed.seriesId, "ser_A");
  assert.equal(parsed.episodeId, "ep02");
  assert.equal(parsed.shotId, "shot-4");
  assert.equal(parsed.shotIndex, 4);
  assert.equal(parsed.roleName, "女主");
  assert.equal(parsed.workId, "vtask_7");
});

test("ADR-0028 Muse API client methods hit expected endpoints and forward isolation payloads", async () => {
  installMockBrowser("secret-token");
  const calls = [];
  globalThis.fetch = async (url, init) => {
    const body = init?.body ? JSON.parse(String(init.body)) : undefined;
    calls.push({ url: String(url), method: init?.method || "GET", body });
    return new Response(
      JSON.stringify({
        ok: true,
        provider: "meta_muse",
        account_id: "acc_1",
        task_id: "vtask_new",
        status: "PENDING",
        task: { task_id: "mct_1", account_id: "acc_1", status: "RUNNING", progress: 10, prompt: "p", created_at: "", updated_at: "" },
        result: { ok: true, account_id: "acc_1", session_closed: true, message: "ok" },
        binding: { id: "msb_1", role: "sidechat", status: "active" },
        old_binding: { id: "msb_m1" },
        new_binding: { id: "msb_m2", generation: 2 },
        rollover_chain: [],
        sidechats: [],
        files: [],
        synced: [],
        skipped: [],
        fallback_uploads: [],
        resolved_refs: [],
      }),
      { status: 200, headers: { "Content-Type": "application/json" } },
    );
  };

  await fetchMuseChatBindings("acc_1", {
    scopeKey: "drama:s1:ep01",
    shotId: "shot-2",
    includeArchived: true,
  });
  await createMuseSideChat("acc_1", {
    scope_key: "drama:s1:ep01",
    shot_id: "shot-2",
    workspace_refs: ["sandbox://workspace/drama/s1/ep01/manifest.md"],
    force_new: true,
  });
  await archiveMuseBinding("acc_1", "msb_1", "manual");
  await rolloverMuseBinding("acc_1", "msb_m1", "manual");
  await fetchMuseWorkspaceFiles("acc_1", {
    scopeKey: "drama:s1:ep01",
    workspaceDir: "/workspace/drama/s1/ep01",
  });
  await syncMuseWorkspaceAssets("acc_1", {
    scope_key: "drama:s1:ep01",
    vault_asset_ids: ["va_1"],
    include_manifest: true,
  });
  await sendMuseChatMessage("acc_1", {
    prompt: "slow dolly in",
    binding_id: "msb_1",
    scope_key: "drama:s1:ep01",
    workspace_refs: ["sandbox://workspace/drama/s1/ep01/refs/char_1.png"],
  });
  await confirmMuseChat("acc_1", {
    binding_id: "msb_1",
    scope_key: "drama:s1:ep01",
    project_id: "proj_1",
    shot_id: "shot-2",
    write_back_final: true,
    archive_sidechat: true,
    sync_to_drama: true,
  });
  await submitVideo("cinematic rain", undefined, 5, "muse-video", undefined, {
    seriesId: "s1",
    projectId: "proj_1",
    episodeId: "ep01",
    shotId: "shot-2",
    museSessionMode: "sidechat",
    workspaceRefs: ["sandbox://workspace/drama/s1/ep01/manifest.md"],
  });

  assert.equal(calls.length, 9);
  assert.match(calls[0].url, /\/muse-chat\/bindings\?.*scope_key=drama%3As1%3Aep01.*shot_id=shot-2.*include_archived=true/);
  assert.equal(calls[1].url, "/admin/api/v1/providers/meta_muse/accounts/acc_1/muse-chat/sidechats");
  assert.equal(calls[1].body.force_new, true);
  assert.equal(calls[2].url, "/admin/api/v1/providers/meta_muse/accounts/acc_1/muse-chat/bindings/msb_1/archive");
  assert.equal(calls[3].url, "/admin/api/v1/providers/meta_muse/accounts/acc_1/muse-chat/bindings/msb_m1/rollover");
  assert.match(calls[4].url, /\/muse-chat\/workspace\/files\?.*scope_key=drama%3As1%3Aep01/);
  assert.equal(calls[5].url, "/admin/api/v1/providers/meta_muse/accounts/acc_1/muse-chat/workspace/sync");
  assert.equal(calls[6].body.binding_id, "msb_1");
  assert.deepEqual(calls[6].body.workspace_refs, ["sandbox://workspace/drama/s1/ep01/refs/char_1.png"]);
  assert.equal(calls[7].body.archive_sidechat, true);
  assert.equal(calls[7].body.sync_to_drama, true);
  assert.equal(calls[8].url, "/admin/api/v1/videos/generations");
  assert.equal(calls[8].body.muse_session_mode, "sidechat");
  assert.deepEqual(calls[8].body.workspace_refs, ["sandbox://workspace/drama/s1/ep01/manifest.md"]);
});
