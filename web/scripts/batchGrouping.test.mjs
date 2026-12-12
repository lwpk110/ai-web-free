import test from "node:test";
import assert from "node:assert/strict";

import {
  buildFilmstripEntries,
  detectNewlySettledVideoTasks,
  formatRelativeTime,
  generateBatchId,
  groupImageBatches,
  groupProjectCollectionRows,
  groupVideoChains,
  groupVideoProjectCollectionRows,
  parseAspectRatioTuple,
  parseStudioHashParams,
  partitionVideoTasks,
  resolveAspectRatioCss,
  resolveImageAspectRatioCss,
  resolveImageStageGridLayout,
  resolveVideoAspectRatioCss,
  resolveVideoChainKey,
  resolveVideoTaskCoverUrl,
  resolveVideoTaskPlayableUrl,
} from "../src/components/studio/batchGrouping.ts";

function makeItem(overrides = {}) {
  const id = overrides.id || "img-1";
  return {
    id,
    url: `/storage/images/${id}.png`,
    prompt: "cyberpunk street in rain",
    model: "gpt-image-2.5-sunburst",
    size: "1024x1024",
    mode: "generations",
    source: "image_studio",
    createdAt: "12:00:00",
    timestamp: 1_700_000_000_000,
    ...overrides,
  };
}

test("generateBatchId produces compact b_ prefixed unique IDs", () => {
  const a = generateBatchId();
  const b = generateBatchId();
  assert.match(a, /^b_[a-z0-9]{8}$/i);
  assert.match(b, /^b_[a-z0-9]{8}$/i);
  assert.notEqual(a, b);
});

test("groupImageBatches groups explicit batchId items regardless of time gap", () => {
  const base = 1_700_000_000_000;
  const items = [
    makeItem({ id: "img-a2", batchId: "b_alpha", timestamp: base + 1000 }),
    makeItem({ id: "img-b1", batchId: "b_beta", timestamp: base + 60_000, prompt: "second prompt" }),
    makeItem({ id: "img-a1", batchId: "b_alpha", timestamp: base + 45_000 }),
  ];

  const batches = groupImageBatches(items);
  assert.equal(batches.length, 2);
  assert.equal(batches[0].batchId, "b_beta");
  assert.equal(batches[0].isLegacy, false);
  assert.equal(batches[0].items.length, 1);

  assert.equal(batches[1].batchId, "b_alpha");
  assert.equal(batches[1].isLegacy, false);
  assert.deepEqual(
    batches[1].items.map((x) => x.id),
    ["img-a1", "img-a2"],
  );
});

test("groupImageBatches applies 20s heuristic window and metadata matching for legacy items", () => {
  const base = 1_700_000_000_000;
  const items = [
    // Same prompt/model/mode/size within 20s -> grouped together
    makeItem({ id: "l1", timestamp: base + 10_000 }),
    makeItem({ id: "l2", timestamp: base + 2_000 }),
    makeItem({ id: "l3", timestamp: base + 0 }),
    // Same prompt/model/mode/size but 35s earlier -> separate legacy batch
    makeItem({ id: "l4", timestamp: base - 35_000 }),
    // Different model within 5s -> separate legacy batch
    makeItem({ id: "l5", timestamp: base + 8_000, model: "flux-schnell" }),
    // Different size within 5s -> separate legacy batch
    makeItem({ id: "l6", timestamp: base + 7_000, size: "1792x1024" }),
    // Different projectId within 5s -> separate legacy batch
    makeItem({ id: "l7", timestamp: base + 6_000, projectId: "proj-moon", projectTitle: "月下故事" }),
  ];

  const batches = groupImageBatches(items);
  assert.equal(batches.length, 5);

  const grouped = batches.find((b) => b.batchId === "legacy:l1");
  assert.ok(grouped);
  assert.equal(grouped.isLegacy, true);
  assert.deepEqual(
    grouped.items.map((x) => x.id),
    ["l1", "l2", "l3"],
  );

  const older = batches.find((b) => b.batchId === "legacy:l4");
  assert.ok(older);
  assert.equal(older.items.length, 1);
});

test("groupImageBatches caps legacy heuristic batches at maxBatchSize (default 8)", () => {
  const base = 1_700_000_000_000;
  const items = Array.from({ length: 10 }, (_, idx) =>
    makeItem({ id: `cap-${idx}`, timestamp: base - idx * 500 }),
  );

  const batches = groupImageBatches(items);
  assert.equal(batches.length, 2);
  assert.equal(batches[0].items.length, 8);
  assert.equal(batches[1].items.length, 2);
});

test("buildFilmstripEntries collapses multi-batch projects into collection cards and keeps fresh batch uncollapsed", () => {
  const base = 1_700_000_000_000;
  const batches = [
    {
      batchId: "b_fresh",
      prompt: "new moon shot",
      projectId: "proj-moon",
      projectTitle: "月下故事",
      latestTimestamp: base + 50_000,
      coverUrl: "/storage/images/fresh.png",
      itemCount: 4,
    },
    {
      batchId: "b_solo",
      prompt: "standalone art",
      latestTimestamp: base + 40_000,
      coverUrl: "/storage/images/solo.png",
      itemCount: 2,
    },
    {
      batchId: "b_moon_2",
      prompt: "moon scene 2",
      projectId: "proj-moon",
      projectTitle: "月下故事",
      latestTimestamp: base + 30_000,
      coverUrl: "/storage/images/moon2.png",
      itemCount: 3,
    },
    {
      batchId: "b_moon_1",
      prompt: "moon scene 1",
      projectId: "proj-moon",
      projectTitle: "月下故事",
      latestTimestamp: base + 10_000,
      coverUrl: "/storage/images/moon1.png",
      itemCoverUrls: ["/storage/images/moon1.png", "/storage/images/moon1b.png"],
      itemCount: 2,
    },
    {
      batchId: "b_whale_only",
      prompt: "whale single batch",
      projectId: "proj-whale",
      projectTitle: "机械鲸鱼之歌",
      latestTimestamp: base + 20_000,
      coverUrl: "/storage/images/whale1.png",
      itemCount: 1,
    },
  ];

  // 1. Freshly generated b_fresh stays standalone at index 0; remaining 2 moon batches still collapse!
  const withBuffer = buildFilmstripEntries(batches, {
    uncollapsedBatchId: "b_fresh",
  });
  assert.equal(withBuffer.length, 4);
  assert.equal(withBuffer[0].kind, "batch");
  assert.equal(withBuffer[0].id, "b_fresh");
  assert.equal(withBuffer[0].isUncollapsedFresh, true);

  assert.equal(withBuffer[1].kind, "batch");
  assert.equal(withBuffer[1].id, "b_solo");

  assert.equal(withBuffer[2].kind, "collection");
  assert.equal(withBuffer[2].projectId, "proj-moon");
  assert.equal(withBuffer[2].batchCount, 2);
  assert.equal(withBuffer[2].totalItemCount, 5);
  assert.deepEqual(withBuffer[2].mosaicUrls, [
    "/storage/images/moon2.png",
    "/storage/images/moon1.png",
    "/storage/images/moon1b.png",
  ]);

  // Single-batch project remains standalone until it has >= 2 batches
  assert.equal(withBuffer[3].kind, "batch");
  assert.equal(withBuffer[3].id, "b_whale_only");

  // 2. After switching away or refreshing (uncollapsedBatchId cleared), b_fresh merges into proj-moon collection at top!
  const collapsed = buildFilmstripEntries(batches, {
    uncollapsedBatchId: null,
  });
  assert.equal(collapsed.length, 3);
  assert.equal(collapsed[0].kind, "collection");
  assert.equal(collapsed[0].projectId, "proj-moon");
  assert.equal(collapsed[0].batchCount, 3);
  assert.equal(collapsed[0].totalItemCount, 9);
  assert.equal(collapsed[0].latestTimestamp, base + 50_000);
});

test("buildFilmstripEntries enforces maxEntries limit", () => {
  const base = 1_700_000_000_000;
  const batches = Array.from({ length: 40 }, (_, i) => ({
    batchId: `b_${i}`,
    latestTimestamp: base - i * 1000,
    coverUrl: `/storage/images/${i}.png`,
    itemCount: 1,
  }));

  const entries = buildFilmstripEntries(batches, { maxEntries: 30 });
  assert.equal(entries.length, 30);
  assert.equal(entries[0].id, "b_0");
  assert.equal(entries[29].id, "b_29");
});

test("groupProjectCollectionRows organizes project studio items by role, shot, and ungrouped", () => {
  const batches = groupImageBatches([
    makeItem({ id: "r1", batchId: "b1", projectId: "p1", roleName: "林月" }),
    makeItem({ id: "s2", batchId: "b2", projectId: "p1", shotIndex: 2, roleName: "林月" }),
    makeItem({ id: "s1", batchId: "b3", projectId: "p1", shotIndex: 1 }),
    makeItem({ id: "u1", batchId: "b4", projectId: "p1" }),
  ]);

  const rows = groupProjectCollectionRows(batches);
  assert.deepEqual(
    rows.map((r) => r.label),
    ["角色 · 林月", "镜头 #1", "镜头 #2 · 林月", "未分组产出"],
  );
});

test("parseStudioHashParams extracts project, shot, role, work, and batch safely", () => {
  assert.deepEqual(
    parseStudioHashParams("#/images?project=proj-1&shot=3&role=%E6%9E%97%E6%9C%88&work=img-99&batch=b_1234"),
    {
      projectId: "proj-1",
      shotIndex: 3,
      roleName: "林月",
      workId: "img-99",
      batchId: "b_1234",
    },
  );
  assert.deepEqual(parseStudioHashParams("#/image"), {});
  assert.deepEqual(parseStudioHashParams("#/image?shot=invalid"), {});
});

test("formatRelativeTime and resolveAspectRatioCss format expected display values", () => {
  const now = new Date("2026-12-09T10:30:00Z").getTime();
  assert.equal(formatRelativeTime(now - 15_000, now), "刚刚");
  assert.equal(formatRelativeTime(now - 5 * 60_000, now), "5 分钟前");
  assert.equal(resolveAspectRatioCss("1792x1024"), "16 / 9");
  assert.equal(resolveAspectRatioCss("1024x1792"), "9 / 16");
  assert.equal(resolveAspectRatioCss("1024x1024"), "1 / 1");
  assert.equal(resolveAspectRatioCss("4:3"), "4 / 3");
});

function makeVideoTask(overrides = {}) {
  const id = overrides.task_id || "vt_1";
  return {
    task_id: id,
    provider: "meta_muse",
    model: "muse-video",
    prompt: "雨夜街头少女回眸",
    duration: 5,
    status: "SUCCEEDED",
    progress: 100,
    video_url: `/v1/videos/files/${id}`,
    source: "video_studio",
    created_at: "2026-12-10T10:00:00Z",
    ...overrides,
  };
}

test("partitionVideoTasks isolates running, failed, and succeeded tasks cleanly", () => {
  const tasks = [
    makeVideoTask({ task_id: "vt_ok_old", status: "SUCCEEDED", created_at: "2026-12-10T09:00:00Z" }),
    makeVideoTask({ task_id: "vt_fail_1", status: "FAILED", error_msg: "timeout", created_at: "2026-12-10T10:05:00Z" }),
    makeVideoTask({ task_id: "vt_run_1", status: "RUNNING", progress: 62, created_at: "2026-12-10T10:10:00Z" }),
    makeVideoTask({ task_id: "vt_pend_1", status: "PENDING", progress: 10, created_at: "2026-12-10T10:12:00Z" }),
    makeVideoTask({ task_id: "vt_ok_new", status: "SUCCEEDED", created_at: "2026-12-10T10:08:00Z" }),
    makeVideoTask({ task_id: "vt_fail_2", status: "FAILED", error_msg: "quota", created_at: "2026-12-10T10:09:00Z" }),
  ];

  const { inProgressTasks, failedTasks, succeededTasks } = partitionVideoTasks(tasks);
  assert.deepEqual(
    inProgressTasks.map((t) => t.task_id),
    ["vt_pend_1", "vt_run_1"],
  );
  assert.deepEqual(
    failedTasks.map((t) => t.task_id),
    ["vt_fail_2", "vt_fail_1"],
  );
  assert.deepEqual(
    succeededTasks.map((t) => t.task_id),
    ["vt_ok_new", "vt_ok_old"],
  );
});

test("groupVideoChains folds refinement chains by root_task_id and transitive parent_task_id", () => {
  const tasks = [
    // Explicit root_task_id chain: v1 -> v2 -> v3
    makeVideoTask({
      task_id: "vt_a1",
      revision: 1,
      project_id: "proj-moon",
      project_title: "月下故事",
      shot_index: 2,
      role_name: "林月",
      cover_path: "/storage/videos/a1.jpg",
      created_at: "2026-12-10T09:00:00Z",
    }),
    makeVideoTask({
      task_id: "vt_a3",
      parent_task_id: "vt_a2",
      root_task_id: "vt_a1",
      revision: 3,
      prompt: "雨夜街头少女回眸 · 慢推精修版",
      cover_path: "/storage/videos/a3.jpg",
      created_at: "2026-12-10T09:20:00Z",
    }),
    makeVideoTask({
      task_id: "vt_a2",
      parent_task_id: "vt_a1",
      root_task_id: "vt_a1",
      revision: 2,
      cover_path: "/storage/videos/a2.jpg",
      created_at: "2026-12-10T09:10:00Z",
    }),
    // Legacy parent_task_id chain without explicit root_task_id
    makeVideoTask({
      task_id: "vt_b1",
      revision: 1,
      created_at: "2026-12-10T08:00:00Z",
    }),
    makeVideoTask({
      task_id: "vt_b2",
      parent_task_id: "vt_b1",
      revision: 2,
      created_at: "2026-12-10T08:05:00Z",
    }),
  ];

  const chains = groupVideoChains(tasks);
  assert.equal(chains.length, 2);

  // Newest chain first (vt_a1 with v3 at 09:20)
  assert.equal(chains[0].chainKey, "vt_a1");
  assert.equal(chains[0].versionCount, 3);
  assert.deepEqual(
    chains[0].versions.map((v) => v.task_id),
    ["vt_a1", "vt_a2", "vt_a3"],
  );
  assert.equal(chains[0].latestTask.task_id, "vt_a3");
  assert.equal(chains[0].coverUrl, "/storage/videos/a3.jpg");
  // Inherited project/shot/role from root v1 when v3 omitted them
  assert.equal(chains[0].projectId, "proj-moon");
  assert.equal(chains[0].projectTitle, "月下故事");
  assert.equal(chains[0].shotIndex, 2);
  assert.equal(chains[0].roleName, "林月");

  // Legacy chain grouped transitively to vt_b1
  assert.equal(chains[1].chainKey, "vt_b1");
  assert.equal(chains[1].versionCount, 2);
  assert.deepEqual(
    chains[1].versions.map((v) => v.task_id),
    ["vt_b1", "vt_b2"],
  );
});

test("resolveVideoChainKey handles parent cycles safely without infinite loop", () => {
  const a = makeVideoTask({ task_id: "cyc_a", parent_task_id: "cyc_b" });
  const b = makeVideoTask({ task_id: "cyc_b", parent_task_id: "cyc_a" });
  const map = new Map([
    ["cyc_a", a],
    ["cyc_b", b],
  ]);
  const key = resolveVideoChainKey(a, map);
  assert.ok(key === "cyc_a" || key === "cyc_b");
});

test("groupVideoChains + buildFilmstripEntries collapses same-project video chains and preserves fresh buffer", () => {
  const tasks = [
    makeVideoTask({
      task_id: "v_fresh",
      project_id: "proj-moon",
      project_title: "月下故事",
      cover_path: "/storage/videos/fresh.jpg",
      created_at: "2026-12-10T12:00:00Z",
    }),
    makeVideoTask({
      task_id: "v_moon_2",
      project_id: "proj-moon",
      project_title: "月下故事",
      cover_path: "/storage/videos/m2.jpg",
      created_at: "2026-12-10T11:30:00Z",
    }),
    makeVideoTask({
      task_id: "v_moon_1",
      project_id: "proj-moon",
      project_title: "月下故事",
      cover_path: "/storage/videos/m1.jpg",
      created_at: "2026-12-10T11:00:00Z",
    }),
    makeVideoTask({
      task_id: "v_moon_1_v2",
      parent_task_id: "v_moon_1",
      root_task_id: "v_moon_1",
      revision: 2,
      cover_path: "/storage/videos/m1_v2.jpg",
      created_at: "2026-12-10T11:10:00Z",
    }),
  ];

  const chains = groupVideoChains(tasks);
  assert.equal(chains.length, 3);

  const likes = chains.map((c) => ({
    batchId: c.chainKey,
    prompt: c.prompt,
    projectId: c.projectId,
    projectTitle: c.projectTitle,
    latestTimestamp: c.latestTimestamp,
    coverUrl: c.coverUrl,
    itemCoverUrls: c.versionCoverUrls,
    itemCount: c.versionCount,
    badgeText: c.versionCount > 1 ? `v×${c.versionCount}` : undefined,
  }));

  // While v_fresh is pinned uncollapsed, it stays at index 0 and remaining 2 moon chains collapse into collection
  const buffered = buildFilmstripEntries(likes, { uncollapsedBatchId: "v_fresh" });
  assert.equal(buffered.length, 2);
  assert.equal(buffered[0].kind, "batch");
  assert.equal(buffered[0].id, "v_fresh");
  assert.equal(buffered[1].kind, "collection");
  assert.equal(buffered[1].batchCount, 2);
  assert.equal(buffered[1].totalItemCount, 3);

  // After switching away, all 3 moon chains fold into one collection card
  const collapsed = buildFilmstripEntries(likes, { uncollapsedBatchId: null });
  assert.equal(collapsed.length, 1);
  assert.equal(collapsed[0].kind, "collection");
  assert.equal(collapsed[0].batchCount, 3);
  assert.equal(collapsed[0].totalItemCount, 4);
});

test("groupVideoProjectCollectionRows groups video chains into role, shot, and ungrouped rows", () => {
  const chains = groupVideoChains([
    makeVideoTask({ task_id: "c_role", project_id: "p1", role_name: "林月", created_at: "2026-12-10T10:00:00Z" }),
    makeVideoTask({ task_id: "c_s2", project_id: "p1", shot_index: 2, role_name: "林月", created_at: "2026-12-10T10:01:00Z" }),
    makeVideoTask({ task_id: "c_s1", project_id: "p1", shot_index: 1, created_at: "2026-12-10T10:02:00Z" }),
    makeVideoTask({ task_id: "c_s1_v2", root_task_id: "c_s1", parent_task_id: "c_s1", revision: 2, created_at: "2026-12-10T10:03:00Z" }),
    makeVideoTask({ task_id: "c_none", project_id: "p1", created_at: "2026-12-10T10:04:00Z" }),
  ]);

  const rows = groupVideoProjectCollectionRows(chains);
  assert.deepEqual(
    rows.map((r) => r.label),
    ["角色 · 林月", "镜头 #1", "镜头 #2 · 林月", "未分组产出"],
  );
  assert.equal(rows[1].chains[0].tagLabel, "v×2");
  assert.equal(rows[2].chains[0].tagLabel, "v1");
});

test("detectNewlySettledVideoTasks identifies background tasks transitioning to SUCCEEDED or FAILED", () => {
  const prev = [
    makeVideoTask({ task_id: "t1", status: "RUNNING" }),
    makeVideoTask({ task_id: "t2", status: "PENDING" }),
    makeVideoTask({ task_id: "t3", status: "SUCCEEDED" }),
    makeVideoTask({ task_id: "t4", status: "RUNNING" }),
  ];
  const next = [
    makeVideoTask({ task_id: "t1", status: "SUCCEEDED" }),
    makeVideoTask({ task_id: "t2", status: "FAILED" }),
    makeVideoTask({ task_id: "t3", status: "SUCCEEDED" }),
    makeVideoTask({ task_id: "t4", status: "RUNNING" }),
  ];

  const { newlySucceeded, newlyFailed } = detectNewlySettledVideoTasks(prev, next);
  assert.deepEqual(
    newlySucceeded.map((t) => t.task_id),
    ["t1"],
  );
  assert.deepEqual(
    newlyFailed.map((t) => t.task_id),
    ["t2"],
  );
});

test("resolveVideoTaskCoverUrl never falls back to MP4 video_url and resolveVideoTaskPlayableUrl prioritizes local_url", () => {
  assert.equal(
    resolveVideoTaskCoverUrl({ cover_path: "/storage/videos/c1.jpg", image_url: "/storage/images/i1.png" }),
    "/storage/videos/c1.jpg",
  );
  assert.equal(
    resolveVideoTaskCoverUrl({ cover_path: "", image_url: "/storage/images/i1.png" }),
    "/storage/images/i1.png",
  );
  assert.equal(resolveVideoTaskCoverUrl({ cover_path: "relative/local.jpg", image_url: "" }), "");

  assert.equal(
    resolveVideoTaskPlayableUrl({
      local_url: "/v1/videos/files/t1",
      storage_url: "https://s3/t1.mp4",
      video_url: "https://upstream/t1.mp4",
    }),
    "/v1/videos/files/t1",
  );
});

test("parseStudioHashParams extracts video jump context including image, audio, and derived_from", () => {
  assert.deepEqual(
    parseStudioHashParams(
      "#/video?project=proj-2&shot=4&role=%E6%9E%97%E6%9C%88&image=%2Fstorage%2Fimages%2F1.png&audio=%2Fstorage%2Faudio%2F2.mp3&derived_from=img%3A1",
    ),
    {
      projectId: "proj-2",
      shotIndex: 4,
      roleName: "林月",
      imageUrl: "/storage/images/1.png",
      audioUrl: "/storage/audio/2.mp3",
      derivedFrom: "img:1",
    },
  );
});

test("parseAspectRatioTuple parses CSS ratios and pixel dimensions safely", () => {
  assert.deepEqual(parseAspectRatioTuple("16 / 9"), [16, 9]);
  assert.deepEqual(parseAspectRatioTuple("9:16"), [9, 16]);
  assert.deepEqual(parseAspectRatioTuple("1024x1792"), [9, 16]);
  assert.deepEqual(parseAspectRatioTuple(""), [1, 1]);
  assert.deepEqual(parseAspectRatioTuple("invalid"), [1, 1]);
});

test("resolveVideoAspectRatioCss prioritizes measured dimensions, then task metadata, defaulting to 16 / 9", () => {
  assert.equal(
    resolveVideoAspectRatioCss(
      { width: 1280, height: 720, aspect_ratio: "9:16", resolution: "720x1280" },
      { width: 1080, height: 1920 },
    ),
    "1080 / 1920",
  );
  assert.equal(
    resolveVideoAspectRatioCss({ width: 720, height: 1280, aspect_ratio: "16:9" }),
    "720 / 1280",
  );
  assert.equal(
    resolveVideoAspectRatioCss({ aspect_ratio: "9:16", resolution: "1280x720" }),
    "9 / 16",
  );
  assert.equal(resolveVideoAspectRatioCss({ resolution: "1024x1024" }), "1 / 1");
  assert.equal(resolveVideoAspectRatioCss({}), "16 / 9");
  assert.equal(resolveVideoAspectRatioCss(null), "16 / 9");
});

test("resolveImageAspectRatioCss prioritizes measured dimensions, then item dimensions/size, defaulting to 1 / 1", () => {
  assert.equal(
    resolveImageAspectRatioCss(
      { width: 1024, height: 1024, size: "1792x1024" },
      { width: 1344, height: 768 },
    ),
    "1344 / 768",
  );
  assert.equal(
    resolveImageAspectRatioCss({ width: 832, height: 1216, size: "1024x1024" }),
    "832 / 1216",
  );
  assert.equal(resolveImageAspectRatioCss({ size: "1792x1024" }), "16 / 9");
  assert.equal(resolveImageAspectRatioCss({ size: "1024x1792" }), "9 / 16");
  assert.equal(resolveImageAspectRatioCss({}), "1 / 1");
  assert.equal(resolveImageAspectRatioCss(null), "1 / 1");
});

test("resolveImageStageGridLayout adapts columns by count, portrait orientation, and container width", () => {
  assert.deepEqual(
    resolveImageStageGridLayout({
      count: 1,
      aspectRatios: ["16 / 9"],
      containerWidth: 1100,
    }),
    { columns: 1, rows: 1, isPortraitRow: false },
  );
  assert.deepEqual(
    resolveImageStageGridLayout({
      count: 2,
      aspectRatios: ["1 / 1", "1 / 1"],
      containerWidth: 900,
    }),
    { columns: 2, rows: 1, isPortraitRow: false },
  );
  assert.deepEqual(
    resolveImageStageGridLayout({
      count: 4,
      aspectRatios: ["9 / 16", "9 / 16", "9 / 16", "9 / 16"],
      containerWidth: 960,
    }),
    { columns: 4, rows: 1, isPortraitRow: true },
  );
  assert.deepEqual(
    resolveImageStageGridLayout({
      count: 4,
      aspectRatios: ["9 / 16", "9 / 16", "9 / 16", "9 / 16"],
      containerWidth: 520,
    }),
    { columns: 2, rows: 2, isPortraitRow: false },
  );
  assert.deepEqual(
    resolveImageStageGridLayout({
      count: 4,
      aspectRatios: ["16 / 9", "16 / 9", "16 / 9", "16 / 9"],
      containerWidth: 1100,
    }),
    { columns: 2, rows: 2, isPortraitRow: false },
  );
  assert.deepEqual(
    resolveImageStageGridLayout({
      count: 6,
      aspectRatios: Array(6).fill("1 / 1"),
      containerWidth: 960,
    }),
    { columns: 4, rows: 2, isPortraitRow: false },
  );
  assert.deepEqual(
    resolveImageStageGridLayout({
      count: 6,
      aspectRatios: Array(6).fill("1 / 1"),
      containerWidth: 640,
    }),
    { columns: 3, rows: 2, isPortraitRow: false },
  );
});
