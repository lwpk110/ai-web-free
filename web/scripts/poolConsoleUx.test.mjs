import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

const NOW_MS = Date.parse("2026-12-13T16:00:00Z");

async function withVite(fn) {
  const vite = await createServer({
    optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, ws: false },
  });
  try {
    return await fn(vite);
  } finally {
    await vite.close();
  }
}

test("Grok image quota UI only appears when usable quota > 0 or a paid plan account exists", async () => {
  await withVite(async (vite) => {
    const { isPaidGrokAccount, summarizeGrokImageQuota } = await vite.ssrLoadModule(
      "/src/components/pool/poolConsoleHelpers.ts"
    );

    assert.equal(isPaidGrokAccount({ plan_type: "" }), false);
    assert.equal(isPaidGrokAccount({ plan_type: "grok_free" }), false);
    assert.equal(isPaidGrokAccount({ plan_type: "free" }), false);
    assert.equal(isPaidGrokAccount({ plan_type: "SuperGrok" }), true);
    assert.equal(isPaidGrokAccount({ plan_type: "premium_plus" }), true);

    // 免费号池全无额度或冷却中 -> 隐藏噪音横幅与行内胶囊
    const freeOnly = summarizeGrokImageQuota(
      [
        { plan_type: "grok_free", image_quota_available: false },
        { plan_type: "grok_free" },
        {
          plan_type: "free",
          image_quota_available: true,
          image_quota_cooldown_until: "2026-12-13T17:00:00Z",
        },
      ],
      NOW_MS
    );
    assert.equal(freeOnly.usable, 0);
    assert.equal(freeOnly.noQuota, 1);
    assert.equal(freeOnly.unprobed, 1);
    assert.equal(freeOnly.cooling, 1);
    assert.equal(freeOnly.paidCount, 0);
    assert.equal(freeOnly.shouldShow, false);

    // 任一账号具备可用生图额度 -> 展示
    const hasUsable = summarizeGrokImageQuota(
      [
        { plan_type: "grok_free", image_quota_available: true },
        { plan_type: "grok_free", image_quota_available: false },
      ],
      NOW_MS
    );
    assert.equal(hasUsable.usable, 1);
    assert.equal(hasUsable.shouldShow, true);

    // 存在付费套餐账号（即便当前未探测）-> 展示
    const hasPaid = summarizeGrokImageQuota(
      [
        { plan_type: "grok_free", image_quota_available: false },
        { plan_type: "SuperGrok", image_quota_available: false },
      ],
      NOW_MS
    );
    assert.equal(hasPaid.usable, 0);
    assert.equal(hasPaid.paidCount, 1);
    assert.equal(hasPaid.shouldShow, true);
  });
});

test("add-account menu converges multi-entry channels and eliminates Muse duplication", async () => {
  await withVite(async (vite) => {
    const { getChannelConfig } = await vite.ssrLoadModule(
      "/src/components/pool/poolChannelConfig.ts"
    );
    const { getChannelAddAccountOptions } = await vite.ssrLoadModule(
      "/src/components/pool/poolConsoleHelpers.ts"
    );

    const grok = getChannelAddAccountOptions("grok", getChannelConfig("grok"));
    assert.deepEqual(
      grok.map((i) => i.kind),
      ["batch", "signup", "chrome"]
    );

    const gemini = getChannelAddAccountOptions("gemini", getChannelConfig("gemini"));
    assert.deepEqual(
      gemini.map((i) => i.kind),
      ["chrome", "wizard", "batch"]
    );

    const muse = getChannelAddAccountOptions("meta_muse", getChannelConfig("meta_muse"));
    assert.deepEqual(
      muse.map((i) => i.kind),
      ["wizard", "batch"]
    );

    for (const singleId of ["chatgpt", "jimeng", "dashscope", "siliconflow"]) {
      const opts = getChannelAddAccountOptions(singleId, getChannelConfig(singleId));
      assert.deepEqual(
        opts.map((i) => i.kind),
        ["batch"]
      );
    }

    for (const builtinId of ["edge_tts", "local_tts"]) {
      const opts = getChannelAddAccountOptions(builtinId, getChannelConfig(builtinId));
      assert.equal(opts.length, 0);
    }
  });
});

test("status filter layout pins 全部/就绪, promotes non-zero anomalies, and folds zero/secondary states", async () => {
  await withVite(async (vite) => {
    const { getChannelConfig } = await vite.ssrLoadModule(
      "/src/components/pool/poolChannelConfig.ts"
    );
    const { buildPoolStatusFilterLayout } = await vite.ssrLoadModule(
      "/src/components/pool/poolConsoleHelpers.ts"
    );

    // 1. 内置单记录服务默认隐藏筛选与搜索工具栏
    const builtinLayout = buildPoolStatusFilterLayout({
      channelCfg: getChannelConfig("edge_tts"),
      stats: { total: 1, active: 1 },
      totalFallback: 1,
      renewingCount: 0,
      proxyIssueCount: 0,
      activeStatusFilter: "",
    });
    assert.equal(builtinLayout.hideToolbar, true);

    // 2. Grok 健康池（无异常）：仅展示 全部/就绪；生图冷却不在 Grok 折叠项中；待命/停用在更多状态
    const healthyGrok = buildPoolStatusFilterLayout({
      channelCfg: getChannelConfig("grok"),
      stats: {
        total: 61,
        active: 61,
        rate_limited: 0,
        expired: 0,
        pending: 0,
        standby: 2,
        banned: 0,
        disabled: 1,
      },
      totalFallback: 61,
      renewingCount: 0,
      proxyIssueCount: 0,
      activeStatusFilter: "",
    });
    assert.equal(healthyGrok.hideToolbar, false);
    assert.deepEqual(
      healthyGrok.visibleTabs.map((t) => `${t.key || "all"}:${t.count}`),
      ["all:61", "active:61"]
    );
    assert.equal(
      healthyGrok.moreTabs.some((t) => t.key === "image_limited"),
      false
    );
    assert.equal(
      healthyGrok.moreTabs.some((t) => t.key === "standby" && t.count === 2),
      true
    );
    assert.equal(
      healthyGrok.moreTabs.some((t) => t.key === "disabled" && t.count === 1),
      true
    );

    // 3. ChatGPT 有过期、封禁、代理失效且选中「待命」
    const mixedGpt = buildPoolStatusFilterLayout({
      channelCfg: getChannelConfig("chatgpt"),
      stats: {
        total: 20,
        active: 12,
        image_limited: 0,
        rate_limited: 0,
        expired: 3,
        pending: 0,
        standby: 2,
        banned: 1,
        disabled: 0,
      },
      totalFallback: 20,
      renewingCount: 0,
      proxyIssueCount: 4,
      activeStatusFilter: "standby",
    });
    assert.deepEqual(
      mixedGpt.visibleTabs.map((t) => `${t.key || "all"}:${t.count}`),
      ["all:20", "active:12", "expired:3", "banned:1", "proxy_issue:4"]
    );
    assert.equal(
      mixedGpt.moreTabs.some((t) => t.key === "image_limited"),
      true
    );
    assert.equal(mixedGpt.activeMoreTab?.key, "standby");
  });
});

test("converged PoolAccountTable, PoolSignupModal, and BulkProxyModal render without redundant controls", async () => {
  await withVite(async (vite) => {
    const { PoolAccountTable } = await vite.ssrLoadModule(
      "/src/components/pool/PoolAccountTable.tsx"
    );
    const { PoolSignupModal } = await vite.ssrLoadModule(
      "/src/components/pool/PoolSignupModal.tsx"
    );
    const { BulkProxyModal } = await vite.ssrLoadModule(
      "/src/components/pool/PoolModals.tsx"
    );

    const noop = () => {};
    const sampleAccount = {
      id: "acc-1",
      email: "free@example.com",
      type: "kami",
      status: "active",
      plan_type: "grok_free",
      has_kami_credentials: true,
      image_quota_available: false,
      total_calls: 3,
      failed_calls: 0,
    };

    const baseTableProps = {
      activeProvider: "grok",
      accounts: [sampleAccount],
      totalPoolCount: 1,
      loading: false,
      hasActiveFilters: false,
      nowMs: NOW_MS,
      selectedAccountIds: new Set(["acc-1"]),
      selectedQueuedCount: 0,
      selectedHasKami: true,
      allVisibleSelected: true,
      actionLoadingKey: null,
      openMenuAccountId: null,
      copiedId: null,
      editingRemarkId: null,
      editingRemarkValue: "",
      savingRemarkId: null,
      remarkError: null,
      bulkOperatingAction: null,
      loggingInKami: false,
      updatingProxy: false,
      cancellingSelected: false,
      loginTaskActive: false,
      proxyUnavailable: false,
      showGrokImageQuota: false,
      onToggleSelectAll: noop,
      onToggleSelect: noop,
      onClearSelection: noop,
      onRowClick: noop,
      onCopyText: noop,
      onOpenEditRemark: noop,
      onChangeRemarkValue: noop,
      onSaveRemark: noop,
      onCancelEditRemark: noop,
      onAction: noop,
      onCancelQueuedAccount: noop,
      onOpenEditCookie: noop,
      onOpenWebAuthForAccount: noop,
      onOpenMuseChat: noop,
      onRequestDelete: noop,
      onMenuOpenChange: noop,
      onOpenImport: noop,
      onResetFilters: noop,
      onBulkAction: noop,
      onLoginSelectedKami: noop,
      onCancelSelectedQueued: noop,
      onOpenBulkProxy: noop,
      onOpenBulkDelete: noop,
    };

    const hiddenQuotaHtml = renderToStaticMarkup(
      createElement(PoolAccountTable, baseTableProps)
    );
    // 免费无额度时隐藏行内生图噪音胶囊
    assert.doesNotMatch(hiddenQuotaHtml, /生图 无额度/);
    // 底部批量栏精简文案：无冗余前缀、无「更多编辑」与平铺「删除」
    assert.match(hiddenQuotaHtml, /已选.*1.*个/);
    assert.match(hiddenQuotaHtml, />测活</);
    assert.match(hiddenQuotaHtml, />重登</);
    assert.match(hiddenQuotaHtml, />改代理</);
    assert.match(hiddenQuotaHtml, />更多</);
    assert.match(hiddenQuotaHtml, /aria-label="取消选择"/);
    assert.doesNotMatch(hiddenQuotaHtml, />更多编辑</);
    assert.doesNotMatch(hiddenQuotaHtml, />修改代理</);
    assert.doesNotMatch(hiddenQuotaHtml, />批量测活</);
    assert.doesNotMatch(hiddenQuotaHtml, />删除</);

    // 方案 A 深色高对比浮岛关键样式特征、视觉层级、Esc 键帽与底部避让留白
    assert.match(hiddenQuotaHtml, /pb-20/);
    assert.match(hiddenQuotaHtml, /pool-bulk-dock-enter/);
    assert.match(hiddenQuotaHtml, /bg-zinc-900\/95/);
    assert.match(hiddenQuotaHtml, /dark:bg-zinc-800\/95/);
    assert.match(hiddenQuotaHtml, /backdrop-blur-md/);
    assert.match(hiddenQuotaHtml, /border-white\/15/);
    assert.match(hiddenQuotaHtml, /dark:border-white\/20/);
    assert.match(hiddenQuotaHtml, /shadow-2xl/);
    assert.match(hiddenQuotaHtml, /bg-emerald-500 text-emerald-950/);
    assert.match(hiddenQuotaHtml, /ring-emerald-500\/25/);
    assert.match(hiddenQuotaHtml, /border-r border-white\/15/);
    assert.match(
      hiddenQuotaHtml,
      /bg-white text-zinc-950 hover:bg-zinc-200 font-semibold border border-white[^>]*>[\s\S]*?>测活</
    );
    assert.match(
      hiddenQuotaHtml,
      /bg-white\/10 text-zinc-100 border border-white\/15 hover:bg-white\/20[^>]*>[\s\S]*?>重登</
    );
    assert.match(
      hiddenQuotaHtml,
      /bg-white\/10 text-zinc-100 border border-white\/15 hover:bg-white\/20[^>]*>[\s\S]*?>改代理</
    );
    assert.match(
      hiddenQuotaHtml,
      /aria-label="更多批量操作"[^>]*class="[^"]*bg-white\/10 text-zinc-100 border border-white\/15 hover:bg-white\/20/
    );
    assert.match(hiddenQuotaHtml, /<kbd[^>]*bg-white\/10[^>]*>Esc<\/kbd>/);

    // 含排队账号时，「取消排队」复用深色浮岛次级按钮样式
    const queuedBulkHtml = renderToStaticMarkup(
      createElement(PoolAccountTable, {
        ...baseTableProps,
        selectedQueuedCount: 2,
      })
    );
    assert.match(
      queuedBulkHtml,
      /bg-white\/10 text-zinc-100 border border-white\/15 hover:bg-white\/20[^>]*><span>取消排队 \(2\)<\/span>/
    );

    // 未选中任何账号时隐藏浮岛且不附加底部避让留白
    const unselectedHtml = renderToStaticMarkup(
      createElement(PoolAccountTable, {
        ...baseTableProps,
        selectedAccountIds: new Set(),
        allVisibleSelected: false,
      })
    );
    assert.doesNotMatch(unselectedHtml, /aria-label="批量操作栏"/);
    assert.doesNotMatch(unselectedHtml, /pb-20/);

    // 校验浮岛入场动效定义（约 150ms 上浮淡入）
    const stylesCss = readFileSync(new URL("../src/styles.css", import.meta.url), "utf8");
    assert.match(stylesCss, /@keyframes pool-bulk-dock-in/);
    assert.match(stylesCss, /translateY\(8px\)/);
    assert.match(stylesCss, /\.pool-bulk-dock-enter[\s\S]*150ms/);

    // 当开启按需生图额度展示时，行内生图胶囊正常渲染
    const shownQuotaHtml = renderToStaticMarkup(
      createElement(PoolAccountTable, {
        ...baseTableProps,
        accounts: [{ ...sampleAccount, image_quota_available: true, image_quota_remaining: 4 }],
        showGrokImageQuota: true,
      })
    );
    assert.match(shownQuotaHtml, /生图 可用/);

    // PoolSignupModal 内置出口切换，不再提示回顶部切换
    const signupHtml = renderToStaticMarkup(
      createElement(PoolSignupModal, {
        open: true,
        providerId: "grok",
        providerName: "Grok (xAI)",
        useProxy: false,
        onChangeUseProxy: noop,
        proxyBlocked: false,
        task: null,
        onClose: noop,
        onTaskChange: noop,
        onSettled: noop,
        onNotice: noop,
      })
    );
    assert.match(signupHtml, /aria-label="浏览器出口切换"/);
    assert.match(signupHtml, />本机直连</);
    assert.match(signupHtml, />号池代理</);
    assert.doesNotMatch(signupHtml, /在号池页顶部的/);

    // BulkProxyModal 单一职责，无冗余状态/危险 Tab
    const proxyModalHtml = renderToStaticMarkup(
      createElement(BulkProxyModal, {
        open: true,
        selectedCount: 2,
        proxyNodes: [],
        bulkProxyUrl: "",
        updatingProxy: false,
        isPlannedProvider: false,
        onChangeProxyUrl: noop,
        onBulkProxyUpdate: noop,
        onClose: noop,
      })
    );
    assert.match(proxyModalHtml, /批量修改出口代理/);
    assert.doesNotMatch(proxyModalHtml, /状态与健康/);
    assert.doesNotMatch(proxyModalHtml, /清理与移除/);
  });
});
