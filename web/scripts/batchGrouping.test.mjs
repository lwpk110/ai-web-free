import test from "node:test";
import assert from "node:assert/strict";

import {
  buildFilmstripEntries,
  formatRelativeTime,
  generateBatchId,
  groupImageBatches,
  groupProjectCollectionRows,
  parseStudioHashParams,
  resolveAspectRatioCss,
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
