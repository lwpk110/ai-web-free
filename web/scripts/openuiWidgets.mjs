import { defineComponent } from "@openuidev/react-lang";
import { z } from "zod/v4";

export const PoolOverviewCard = defineComponent({
  name: "PoolOverviewCard",
  description:
    "Displays real-time AI-Web-Free account pool statistics and health metrics for a provider (e.g. chatgpt) with a live probe action button.",
  props: z.object({
    provider: z.string(),
    title: z.string().optional(),
  }),
  component: () => null,
});

export const AccountDiagnosticTable = defineComponent({
  name: "AccountDiagnosticTable",
  description:
    "Renders an interactive diagnostic table of accounts in the pool with live Probe, Refresh, and Enable/Disable actions.",
  props: z.object({
    provider: z.string(),
    statusFilter: z.string().optional(),
  }),
  component: () => null,
});

export const ImageStudioCard = defineComponent({
  name: "ImageStudioCard",
  description:
    "Interactive GPT-Image-2.5 generation studio card. Can generate images directly inside the conversation using gpt-image-2.5-sunburst or gpt-image-2.5-flare.",
  props: z.object({
    prompt: z.string(),
    model: z.string().optional(),
    size: z.string().optional(),
    quality: z.string().optional(),
  }),
  component: () => null,
});

export const PlatformDiagnosisCard = defineComponent({
  name: "PlatformDiagnosisCard",
  description:
    "Displays live 5-category platform root-cause diagnostics (account bans, 403 WAF/proxy blocks, 401 token expiry, 429 rate limits, proxy circuit-breakers) with one-click safe repairs and confirmed banned-account cleanup.",
  props: z.object({
    title: z.string().optional(),
    focus: z
      .enum([
        "all",
        "banned",
        "waf_proxy_block",
        "token_expired",
        "rate_limit",
        "proxy_breaker",
      ])
      .optional(),
  }),
  component: () => null,
});

export const MediaCrawlerCard = defineComponent({
  name: "MediaCrawlerCard",
  description:
    "Searches the existing local system asset library first, then crawls public web pages or media links to preview and cache/clone voices (短剧音色), reference images (参考图), or video clips (视频素材) into the reusable system library.",
  props: z.object({
    query: z.string().optional(),
    targetUrl: z.string().optional(),
    mediaKind: z.enum(["auto", "voice", "image", "video"]).optional(),
    role: z.string().optional(),
  }),
  component: () => null,
});
