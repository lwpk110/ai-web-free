import type { AccountView, PoolStats } from "../../api/client";
import type { ChannelConfig } from "./poolChannelConfig";

const FREE_PLAN_PATTERN =
  /^(?:free|grok[_-]?free|free[_-]?(?:tier|daily|plan|user|account)|permanent[_-]?free|anonymous|noauth|trial)$/i;

export interface GrokImageQuotaSummary {
  usable: number;
  total: number;
  noQuota: number;
  cooling: number;
  unprobed: number;
  paidCount: number;
  shouldShow: boolean;
}

/**
 * 判断 Grok 账号是否属于付费套餐（如 SuperGrok / Premium / Heavy / Pro 等非免费套餐）。
 */
export function isPaidGrokAccount(
  account: Pick<AccountView, "plan_type">
): boolean {
  const plan = (account.plan_type || "").trim();
  if (!plan) return false;
  return !FREE_PLAN_PATTERN.test(plan);
}

/**
 * 汇总 Grok 生图额度状态并决定是否按需展示顶栏横幅与行内生图胶囊：
 * 仅当存在可用生图额度（usable > 0）或存在付费套餐账号时展示，避免免费号池长期出现 0/N 噪音。
 */
export function summarizeGrokImageQuota(
  accounts: Array<
    Pick<
      AccountView,
      | "plan_type"
      | "image_quota_available"
      | "image_quota_checked_at"
      | "image_quota_cooldown_until"
    >
  >,
  nowMs: number = Date.now()
): GrokImageQuotaSummary {
  const isCooling = (account: { image_quota_cooldown_until?: string }) =>
    Date.parse(account.image_quota_cooldown_until ?? "") > nowMs;

  let usable = 0;
  let noQuota = 0;
  let cooling = 0;
  let unprobed = 0;
  let paidCount = 0;

  for (const account of accounts) {
    if (isPaidGrokAccount(account)) {
      paidCount += 1;
    }
    if (isCooling(account)) {
      cooling += 1;
      continue;
    }
    if (account.image_quota_available === true) {
      usable += 1;
    } else if (account.image_quota_available === false) {
      noQuota += 1;
    } else if (!account.image_quota_checked_at) {
      unprobed += 1;
    }
  }

  return {
    usable,
    total: accounts.length,
    noQuota,
    cooling,
    unprobed,
    paidCount,
    shouldShow: usable > 0 || paidCount > 0,
  };
}

export type AddAccountActionKind = "batch" | "wizard" | "chrome" | "signup";

export interface AddAccountOption {
  kind: AddAccountActionKind;
  label: string;
  title?: string;
}

/**
 * 生成各渠道的账号入池方式清单：
 * - 单入口渠道返回 1 项，顶栏直接渲染「+ 导入账号」按钮；
 * - 多入口渠道（Grok / Gemini / Meta AI Muse）返回 2~3 项，统一收纳进「+ 添加账号 ▾」下拉。
 */
export function getChannelAddAccountOptions(
  providerId: string,
  channelCfg: Pick<
    ChannelConfig,
    "supportsImport" | "supportsGuidedSignup" | "supportsOAuthWizard"
  >
): AddAccountOption[] {
  if (!channelCfg.supportsImport) return [];

  if (providerId === "grok") {
    const items: AddAccountOption[] = [
      {
        kind: "batch",
        label: "批量导入卡密 / SSO",
        title: "支持自动混合识别卡密与 SSO Cookie 批量入池",
      },
    ];
    if (channelCfg.supportsGuidedSignup) {
      items.push({
        kind: "signup",
        label: "引导式注册新账号",
        title: "人工在环引导式注册：打开官方注册页并预填邮箱，人机验证由本人完成",
      });
    }
    items.push({
      kind: "chrome",
      label: "从本机 Chrome 提取 SSO",
      title: "从本机 Chrome 调试端口或 Profile 提取 Grok SSO Cookie",
    });
    return items;
  }

  if (providerId === "gemini") {
    return [
      {
        kind: "chrome",
        label: "本机 Chrome 一键同步",
        title: "连接本机 Chrome 调试端口或 Profile 自动提取 Gemini 凭据",
      },
      {
        kind: "wizard",
        label: "Web 授权向导",
        title: "启动独立持久化授权浏览器完成登录并捕获 Cookie",
      },
      {
        kind: "batch",
        label: "Cookie 批量导入",
        title: "粘贴 Cookie-Editor JSON、Cookie Header 或四段式批量行",
      },
    ];
  }

  if (providerId === "meta_muse") {
    return [
      {
        kind: "wizard",
        label: "Web 扫码 / 浏览器授权",
        title: "通过授权浏览器或本机 Chrome 捕获 Muse 会话与真实邮箱",
      },
      {
        kind: "batch",
        label: "Cookie 批量导入",
        title: "批量粘贴 Muse Cookie 与备注信息入池",
      },
    ];
  }

  return [
    {
      kind: "batch",
      label: "导入账号",
    },
  ];
}

export interface StatusFilterOption {
  key: string;
  label: string;
  count: number;
  tone?: "default" | "warn" | "danger";
}

export interface PoolStatusFilterLayout {
  /** 是否应隐藏整条筛选与搜索工具栏（例如内置免费服务账号数 ≤ 1 时） */
  hideToolbar: boolean;
  /** 直接平铺展示的状态胶囊（常驻全部/就绪 + 非零异常态） */
  visibleTabs: StatusFilterOption[];
  /** 收纳进「更多状态 ▾」的次级状态（待命/停用及全部 0 计数状态） */
  moreTabs: StatusFilterOption[];
  /** 当前选中状态是否位于「更多状态 ▾」之中 */
  activeMoreTab: StatusFilterOption | null;
}

/**
 * 构建收敛后的状态筛选栏布局：
 * - 内置免费服务且账号数 ≤ 1（无激活筛选时）隐藏整条工具栏；
 * - 常驻：全部 (N)、就绪 (N)；
 * - 异常态（生图冷却/全局429/续期中/过期/待激活/封禁/代理失效）仅在 count > 0 或当前被选中时外露；
 * - 待命、停用以及其余 count === 0 状态收纳进「更多状态 ▾」。
 */
export function buildPoolStatusFilterLayout(params: {
  channelCfg: Pick<
    ChannelConfig,
    "isBuiltinService" | "supportsProxyBinding" | "supportsImageCooldown"
  >;
  stats: PoolStats | null;
  totalFallback: number;
  renewingCount: number;
  proxyIssueCount: number;
  activeStatusFilter: string;
  hasSearch?: boolean;
}): PoolStatusFilterLayout {
  const {
    channelCfg,
    stats,
    totalFallback,
    renewingCount,
    proxyIssueCount,
    activeStatusFilter,
    hasSearch = false,
  } = params;

  const total = stats?.total ?? totalFallback;
  const hideToolbar =
    Boolean(channelCfg.isBuiltinService) &&
    total <= 1 &&
    !activeStatusFilter &&
    !hasSearch;

  const visibleTabs: StatusFilterOption[] = [
    { key: "", label: "全部", count: total },
    { key: "active", label: "就绪", count: stats?.active ?? 0 },
  ];

  const moreTabs: StatusFilterOption[] = [];

  const imageLimitedCount = stats?.image_limited ?? 0;
  const includeImageLimited =
    Boolean(channelCfg.supportsImageCooldown) ||
    imageLimitedCount > 0 ||
    activeStatusFilter === "image_limited";

  const abnormalSpecs: StatusFilterOption[] = [
    ...(includeImageLimited
      ? [
          {
            key: "image_limited",
            label: "生图冷却",
            count: imageLimitedCount,
            tone: "warn" as const,
          },
        ]
      : []),
    {
      key: "rate_limited",
      label: "全局429",
      count: stats?.rate_limited ?? 0,
      tone: "danger",
    },
    {
      key: "renewing",
      label: "续期中",
      count: renewingCount,
      tone: "default",
    },
    {
      key: "expired",
      label: "过期",
      count: stats?.expired ?? 0,
      tone: "danger",
    },
    {
      key: "pending",
      label: "待激活",
      count: stats?.pending ?? 0,
      tone: "warn",
    },
    {
      key: "banned",
      label: "封禁",
      count: stats?.banned ?? 0,
      tone: "danger",
    },
    ...(channelCfg.supportsProxyBinding
      ? [
          {
            key: "proxy_issue",
            label: "代理失效",
            count: proxyIssueCount,
            tone: "warn" as const,
          },
        ]
      : []),
  ];

  for (const item of abnormalSpecs) {
    if (item.count > 0 || activeStatusFilter === item.key) {
      visibleTabs.push(item);
    } else {
      moreTabs.push(item);
    }
  }

  // 待命与停用始终收纳进「更多状态 ▾」（选中时在触发按钮高亮显示）
  const secondarySpecs: StatusFilterOption[] = [
    { key: "standby", label: "待命", count: stats?.standby ?? 0 },
    { key: "disabled", label: "停用", count: stats?.disabled ?? 0 },
  ];
  moreTabs.push(...secondarySpecs);

  const activeMoreTab =
    moreTabs.find((item) => item.key === activeStatusFilter) ?? null;

  return {
    hideToolbar,
    visibleTabs,
    moreTabs,
    activeMoreTab,
  };
}
