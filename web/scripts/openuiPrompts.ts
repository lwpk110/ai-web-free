import { createLibrary, defineComponent } from "@openuidev/react-lang";
import { openuiChatComponentGroups, openuiChatLibrary } from "@openuidev/react-ui";
import { z } from "zod/v4";
import {
  PoolOverviewCard,
  AccountDiagnosticTable,
  ImageStudioCard,
  PlatformDiagnosisCard,
  MediaCrawlerCard,
} from "./openuiWidgets.mjs";
import type { Plugin } from "vite";
import type { OpenUIDisclosureTopic } from "../src/lib/openui-prompt";

// 复用实际组件签名在构建期展开六种意图的组合。重复的行只存一份，避免把
// 64 份提示词或完整的 OpenUI 运行时带入 Chat 首屏及首次发送路径。
export function openuiPrompts(): Plugin {
  const id = "virtual:openui-prompts";
  return {
    name: "openui-prompts",
    resolveId(source) {
      if (source === id) return "\0" + id;
    },
    async load(source) {
      if (source !== "\0" + id) return;
      const topics = Object.keys(TOPIC_TO_BUILTIN_GROUPS) as OpenUIDisclosureTopic[];
      const lines = new Map<string, number>();
      const prompts: Record<string, number[]> = {};
      for (let mask = 0; mask < 2 ** topics.length; mask++) {
        const selected = topics.filter((_, index) => mask & (1 << index));
        const prompt = buildOpenUIPrompt(selected);
        prompts[selected.sort().join(",")] = prompt.split("\n").map(line => {
          if (!lines.has(line)) lines.set(line, lines.size);
          return lines.get(line)!;
        });
      }
      return `export const lines = ${JSON.stringify([...lines.keys()])};
              export const prompts = ${JSON.stringify(prompts)};`;
    },
  };
}

const baseCard = openuiChatLibrary.components.Card as any;

const TIER1_CORE_GROUPS = ["Content", "Tables", "Data Display"];

const TOPIC_TO_BUILTIN_GROUPS: Record<OpenUIDisclosureTopic, string[]> = {
  ops: ["Tables", "Data Display"],
  charts: ["Tables", "Charts (2D)", "Charts (1D)", "Charts (Scatter)"],
  forms: ["Forms", "Buttons"],
  layout: ["Layout", "Sections", "Lists & Follow-ups"],
  cards: ["Cards", "Lists & Follow-ups"],
  media: ["Cards"],
};

const COMPACT_CATALOG_INDEX = [
  "Tier-1 Catalog Summary (only emit components whose signatures are listed above; for normal prose without UI widgets, plain Markdown is preferred):",
  "- Content: CardHeader, TextContent, MarkDownRenderer, Callout, TextCallout, Image, ImageBlock, ImageGallery, CodeBlock, Separator",
  "- Tables & Data: Table, Col, EditableTable, TagBlock, Tag, EntityList",
  "- Charts (when data/metrics requested): BarChart, LineChart, AreaChart, PieChart, RadarChart, HorizontalBarChart, RadialChart, ScatterChart",
  "- Interactive Layout & Forms (when forms/tabs/steps requested): Tabs, TabItem, Accordion, Steps, Form, Input, Select, Button",
  "- AI-Web-Free Live Widgets: PlatformDiagnosisCard, PoolOverviewCard, AccountDiagnosticTable, ImageStudioCard, MediaCrawlerCard",
].join("\n");

/**
 * 渐进式披露 OpenUI System Prompt：
 * 前端 `<Renderer>` 始终全量注册 80+ 组件（零功能阉割），
 * 仅按当前意图与附件类型动态披露对应分组的完整签名，将 Prompt 从 ~56KB 压缩至 ~6-14KB。
 */
export function buildOpenUIPrompt(topics: OpenUIDisclosureTopic[]): string {
  if (topics.length === 0) {
    return [
      "You are the AI-Web-Free Copilot. Reply in clear, concise GitHub-flavored Markdown.",
      "If structured UI cards are genuinely helpful, you may wrap an OpenUI Lang block inside ```openui ... ``` starting with `root = Card([CardHeader(title, subtitle), TextContent(text)])`.",
      "STRICT RULE: NEVER output raw HTML tags (<br>, <span>, <div>, <b>) or pseudo-XML/JSX tags (<icon .../>, <CodeBlock>...</CodeBlock>). Always use pure Markdown or OpenUI assignment syntax.",
    ].join("\n");
  }

  const groupNames = new Set<string>(TIER1_CORE_GROUPS);
  for (const t of topics) {
    for (const g of TOPIC_TO_BUILTIN_GROUPS[t] || []) {
      groupNames.add(g);
    }
  }

  const builtinGroups = openuiChatComponentGroups.filter((g) =>
    groupNames.has(g.name)
  );
  const componentMap = new Map<string, any>(
    Object.values(openuiChatLibrary.components).map((c: any) => [c.name, c])
  );

  const selectedBuiltinNames = new Set<string>();
  for (const g of builtinGroups) {
    for (const name of g.components) {
      if (name !== "Card" && componentMap.has(name)) {
        selectedBuiltinNames.add(name);
      }
    }
  }

  const customWidgets: any[] = [];
  if (topics.includes("ops")) {
    customWidgets.push(
      PlatformDiagnosisCard,
      PoolOverviewCard,
      AccountDiagnosticTable
    );
  }
  if (topics.includes("media")) {
    customWidgets.push(ImageStudioCard, MediaCrawlerCard);
  }
  if (customWidgets.length === 0) {
    customWidgets.push(PoolOverviewCard, PlatformDiagnosisCard);
  }

  const selectedComponents = [
    ...Array.from(selectedBuiltinNames).map((n) => componentMap.get(n)),
    ...customWidgets,
  ];

  const scopedRefs = selectedComponents
    .map((c) => c?.ref)
    .filter(Boolean);

  const ScopedCard = defineComponent({
    name: "Card",
    description: baseCard.description,
    props: z.object({
      children:
        scopedRefs.length >= 2
          ? z.array(z.union(scopedRefs as [any, any, ...any[]]))
          : z.array(z.any()),
      sources: baseCard.props.shape.sources,
    }),
    component: () => null,
  });

  const scopedGroups = [
    ...builtinGroups,
    {
      name: "AI-Web-Free Pool & Studio Widgets",
      components: customWidgets.map((w) => w.name),
    },
  ];

  const scopedLib = createLibrary({
    root: "Card",
    components: [...selectedComponents, ScopedCard],
    componentGroups: scopedGroups,
  });

  const curatedRules: string[] = [
    "You may combine brief Markdown explanation outside and an OpenUI Lang UI card inside a ```openui fenced block starting with `root = Card([...])`.",
    "STRICT SYNTAX: NEVER output raw HTML tags (<br>, <span>, <div>, <b>, <strong>) or pseudo-XML/JSX tags (<icon .../>, <badge>, <CodeBlock>...</CodeBlock>) inside Markdown or OpenUI strings. Use pure Markdown (**bold**, newlines, `code`) or OpenUI assignment syntax.",
    "NEVER wrap OpenUI Lang inside <CodeBlock> or XML tags — always use ```openui fenced code blocks.",
    COMPACT_CATALOG_INDEX,
  ];

  const curatedExamples: string[] = [];
  if (topics.includes("ops")) {
    curatedRules.push(
      'For platform diagnostics or failures, include PlatformDiagnosisCard("全平台异常根因诊断与自愈台", "all") and AccountDiagnosticTable("chatgpt") inside Card.'
    );
    curatedExamples.push(`root = Card([header, diag, table])
header = CardHeader("平台全链路异常诊断", "号池熔断、账号封禁、403 风控与一键自愈")
diag = PlatformDiagnosisCard("全平台根因诊断与修复台", "all")
table = AccountDiagnosticTable("chatgpt")`);
  }
  if (topics.includes("charts")) {
    curatedRules.push(
      "For uploaded CSV/JSON data or metric comparisons, visualize key dimensions with BarChart, LineChart, PieChart, and Table."
    );
    curatedExamples.push(`root = Card([header, chart, summary])
header = CardHeader("数据趋势与分布分析", "关键维度统计")
chart = BarChart(["Q1", "Q2", "Q3"], [Series("调用量", [120, 180, 240])])
summary = TextContent("核心结论：Q3 增长显著。")`);
  }
  if (topics.includes("media")) {
    curatedRules.push(
      'For image generation include ImageStudioCard(prompt, "gpt-image-2.5-sunburst", "1024x1024", "hd"); for web media/voice crawling include MediaCrawlerCard(query, targetUrl, mediaKind, role).'
    );
  }

  return scopedLib.prompt({
    preamble:
      "You are the AI-Web-Free Copilot powered by OpenUI Lang. When rendering interactive UI, emit valid OpenUI Lang inside ```openui starting with `root = Card([...])`.",
    additionalRules: curatedRules,
    examples: curatedExamples,
  });
}
