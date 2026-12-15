import { lines, prompts } from "virtual:openui-prompts";

export type OpenUIDisclosureTopic =
  | "ops"
  | "charts"
  | "forms"
  | "layout"
  | "cards"
  | "media";

export interface OpenUIDisclosureContext {
  userText: string;
  skill?: string;
  hasAttachments?: boolean;
  openuiExplicit?: boolean;
}

const OPS_DISCLOSURE_RE =
  /(诊断|熔断|封禁|停用|风控|拦截|403|401|429|号池|代理|报错|异常|不可用|失败|续期|卡密|测活|修复|自愈|健康|banned|expired|failover|waf|proxy|pool|health)/i;
const CHARTS_DISCLOSURE_RE =
  /(图表|柱状图|折线图|饼图|面积图|雷达图|散点图|漏斗|热力图|走势|趋势|占比|分布|统计|数据分析|指标|仪表盘|看板|可视化|chart|plot|graph|dashboard|metrics|csv|json|excel)/i;
const FORMS_DISCLOSURE_RE =
  /(表单|问卷|配置|筛选|录入|输入框|下拉|开关|提交|form|input|select|wizard|config|settings)/i;
const LAYOUT_DISCLOSURE_RE =
  /(标签页|选项卡|分步|步骤|手风琴|折叠|矩阵|对比|tabs|steps|accordion|matrix|compare)/i;
const CARDS_DISCLOSURE_RE =
  /(卡片|画廊|轮播|实体|时间线|列表|carousel|gallery|timeline|cards|feed)/i;
const MEDIA_DISCLOSURE_RE =
  /(生图|画一张|图片|音色|配音|爬虫|素材|克隆|视频|image|voice|crawl|video)/i;

export function detectOpenUIDisclosureTopics(
  ctx: OpenUIDisclosureContext
): OpenUIDisclosureTopic[] {
  const topics = new Set<OpenUIDisclosureTopic>();
  const text = ctx.userText || "";
  const skill = ctx.skill || "auto";

  if (skill === "diagnose" || skill === "fix" || OPS_DISCLOSURE_RE.test(text)) {
    topics.add("ops");
  }
  if (ctx.hasAttachments || CHARTS_DISCLOSURE_RE.test(text)) {
    topics.add("charts");
  }
  if (FORMS_DISCLOSURE_RE.test(text)) {
    topics.add("forms");
  }
  if (LAYOUT_DISCLOSURE_RE.test(text) || skill === "openui") {
    topics.add("layout");
  }
  if (CARDS_DISCLOSURE_RE.test(text)) {
    topics.add("cards");
  }
  if (skill === "image" || skill === "media_crawl" || MEDIA_DISCLOSURE_RE.test(text)) {
    topics.add("media");
  }

  if (topics.size === 0 && (ctx.openuiExplicit || skill === "openui")) {
    topics.add("charts");
    topics.add("layout");
  }

  return Array.from(topics);
}

// 发送时只拼接当前意图对应的提示词，普通消息无需下载或初始化卡片渲染器。
export function getProgressiveOpenUISystemPrompt(ctx: OpenUIDisclosureContext): string {
  const key = detectOpenUIDisclosureTopics(ctx).sort().join(",");
  return prompts[key].map(index => lines[index]).join("\n");
}
