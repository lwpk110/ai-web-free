# Channel brand marks

Local, pure-vector (`viewBox="0 0 24 24"`) provider marks used by `ChannelMark.tsx` across the account pool sidebar, overview cards, creation studios, and cloud key modals. All brand artwork and trademarks belong to their respective owners and are used purely as decorative channel identifiers.

| Channel | Asset / Source | Notes |
| --- | --- | --- |
| ChatGPT | Inline `OPENAI_PATH` in `ChannelMark.tsx` | Full-bleed `24x24` OpenAI Blossom rendered in emerald (`#0D8A6A` / `#10B981`) with `currentColor` dark/light support. |
| Grok (xAI) | Inline `GROK_PATH` in `ChannelMark.tsx` | Unclipped `24x24` Grok slash-orbit silhouette rendered in graphite (`#18181B`) / crisp white (`#FAFAFA`). |
| Gemini Web | `gemini.svg` | Pure-vector 4-color Google Gemini sparkle (no embedded raster JPEG). |
| Meta AI Muse | `meta-ai.svg` | Pure-vector Meta AI iridescent luminous ring (`#00E5C4` / `#0064E0` / `#6366F1` / `#D946EF`). |
| 即梦 (Jimeng) | `jimeng.svg` | Pure-vector transparent-background Jimeng dual-spark (`#06B6D4` / `#2563EB` / `#FACC15`). |
| 阿里云百炼 | `bailian.svg` | Pure-vector Alibaba Cloud Bailian isometric C-cube hexagon (`#7347FF` / `#1C54E3` / `#00EAD1`). |
| 硅基流动 | `siliconflow.svg` | Pure-vector SiliconFlow stepped ribbon mark with luminous violet gradient (`#6E29F6` → `#8B5CF6`). |
| Edge TTS | `edge-tts.svg` | Pure-vector neural speech waveform in Microsoft Edge ocean-blue → cyan → emerald gradient. |
| 自定义 / 云端 TTS | `custom-tts.svg` | Pure-vector cloud silhouette with integrated acoustic bars in indigo → sky gradient. |
| Claude Web | `claude.svg` | Pure-vector Anthropic Claude terracotta (`#D97757`) starburst. |
| DeepSeek Web | `deepseek.svg` | Pure-vector official DeepSeek whale silhouette in brand blue (`#4D6BFE`). |

Overview (`all`) uses Lucide `LayoutGrid`; unknown channels fall back to neutral `Layers`. Every channel sits inside a unified `20x20` (`size-5`) `rounded-md` subtle brand-tinted tile with an inset hairline ring for consistent alignment and clarity in Porcelain light and dark themes.
