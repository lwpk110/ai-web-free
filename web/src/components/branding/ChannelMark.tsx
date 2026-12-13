import { Layers, LayoutGrid, type LucideIcon } from "lucide-react";
import bailian from "./channel-marks/bailian.svg";
import claude from "./channel-marks/claude.svg";
import customTTS from "./channel-marks/custom-tts.svg";
import deepseek from "./channel-marks/deepseek.svg";
import edgeTTS from "./channel-marks/edge-tts.svg";
import gemini from "./channel-marks/gemini.svg";
import jimeng from "./channel-marks/jimeng.svg";
import metaAI from "./channel-marks/meta-ai.svg";
import siliconflow from "./channel-marks/siliconflow.svg";

type Mark =
  | { src: string; tile: string; glyphSize?: string }
  | { path: string; color: string; tile: string; glyphSize?: string; fillRule?: "evenodd" | "nonzero" }
  | { Icon: LucideIcon; color: string; tile: string; glyphSize?: string };

const OPENAI_PATH =
  "M9.205 8.658v-2.26c0-.19.072-.333.238-.428l4.543-2.616c.619-.357 1.356-.523 2.117-.523 2.854 0 4.662 2.212 4.662 4.566 0 .167 0 .357-.024.547l-4.71-2.759a.797.797 0 0 0-.856 0l-5.97 3.473Zm10.609 8.8V12.06c0-.333-.143-.57-.429-.737l-5.97-3.473 1.95-1.118a.433.433 0 0 1 .476 0l4.543 2.617c1.309.76 2.189 2.378 2.189 3.948 0 1.808-1.07 3.473-2.76 4.163ZM7.802 12.703l-1.95-1.142c-.167-.095-.239-.238-.239-.428V5.899c0-2.545 1.95-4.472 4.591-4.472 1 0 1.927.333 2.712.928L8.23 5.067c-.285.166-.428.404-.428.737v6.898ZM12 15.128l-2.795-1.57v-3.33L12 8.658l2.795 1.57v3.33L12 15.128Zm1.796 7.23c-1 0-1.927-.332-2.712-.927l4.686-2.712c.285-.166.428-.404.428-.737v-6.898l1.974 1.142c.167.095.238.238.238.428v5.233c0 2.545-1.974 4.472-4.614 4.472Zm-5.637-5.303-4.544-2.617c-1.308-.761-2.188-2.378-2.188-3.948A4.482 4.482 0 0 1 4.21 6.327v5.423c0 .333.143.571.428.738l5.947 3.449-1.95 1.118a.432.432 0 0 1-.476 0Zm-.262 3.9c-2.688 0-4.662-2.021-4.662-4.519 0-.19.024-.38.047-.57l4.686 2.71c.286.167.571.167.856 0l5.97-3.448v2.26c0 .19-.07.333-.237.428l-4.543 2.616c-.619.357-1.356.523-2.117.523Zm5.899 2.83a5.947 5.947 0 0 0 5.827-4.756C22.287 18.339 24 15.84 24 13.296c0-1.665-.713-3.282-1.998-4.448.119-.5.19-.999.19-1.498 0-3.401-2.759-5.947-5.946-5.947-.642 0-1.26.095-1.88.31A5.962 5.962 0 0 0 10.205 0a5.947 5.947 0 0 0-5.827 4.757C1.713 5.447 0 7.945 0 10.49c0 1.666.713 3.283 1.998 4.448-.119.5-.19 1-.19 1.499 0 3.401 2.759 5.946 5.946 5.946.642 0 1.26-.095 1.88-.309a5.96 5.96 0 0 0 4.162 1.713Z";

const GROK_PATH =
  "M9.27 15.29l7.978-5.897c.391-.29.95-.177 1.137.272.98 2.369.542 5.215-1.41 7.169-1.951 1.954-4.667 2.382-7.149 1.406l-2.711 1.257c3.889 2.661 8.611 2.003 11.562-.953 2.341-2.344 3.066-5.539 2.388-8.42l.006.007c-.983-4.232.242-5.924 2.75-9.383.06-.082.12-.164.179-.248l-3.301 3.305v-.01L9.267 15.292M7.623 16.723c-2.792-2.67-2.31-6.801.071-9.184 1.761-1.763 4.647-2.483 7.166-1.425l2.705-1.25a7.808 7.808 0 0 0-1.829-1A8.975 8.975 0 0 0 5.984 5.83c-2.533 2.536-3.33 6.436-1.962 9.764 1.022 2.487-.653 4.246-2.34 6.022-.599.63-1.199 1.259-1.682 1.925l7.62-6.815";

const neutralTile =
  "bg-slate-900/[0.05] ring-slate-900/10 dark:bg-white/[0.08] dark:ring-white/12";
const slateColor = "text-slate-600 dark:text-slate-300";

const marks = new Map<string, Mark>([
  ["all", { Icon: LayoutGrid, color: slateColor, tile: neutralTile }],
  [
    "chatgpt",
    {
      path: OPENAI_PATH,
      fillRule: "evenodd",
      color: "text-[#0D8A6A] dark:text-[#10B981]",
      tile: "bg-[#10A37F]/10 ring-[#10A37F]/20 dark:bg-[#10A37F]/18 dark:ring-[#10A37F]/30",
    },
  ],
  [
    "grok",
    {
      path: GROK_PATH,
      fillRule: "evenodd",
      color: "text-[#18181B] dark:text-[#FAFAFA]",
      tile: "bg-zinc-900/[0.06] ring-zinc-900/12 dark:bg-white/[0.10] dark:ring-white/16",
    },
  ],
  [
    "gemini",
    {
      src: gemini,
      glyphSize: "size-[15px]",
      tile: "bg-[#3186FF]/10 ring-[#3186FF]/20 dark:bg-[#3186FF]/18 dark:ring-[#60A5FA]/28",
    },
  ],
  [
    "meta_muse",
    {
      src: metaAI,
      tile: "bg-[#2563EB]/10 ring-[#2563EB]/20 dark:bg-[#3B82F6]/18 dark:ring-[#60A5FA]/28",
    },
  ],
  [
    "jimeng",
    {
      src: jimeng,
      glyphSize: "size-[15px]",
      tile: "bg-[#0284C7]/10 ring-[#0284C7]/20 dark:bg-[#06B6D4]/16 dark:ring-[#22D3EE]/26",
    },
  ],
  [
    "dashscope",
    {
      src: bailian,
      tile: "bg-[#6366F1]/10 ring-[#6366F1]/20 dark:bg-[#6366F1]/18 dark:ring-[#818CF8]/28",
    },
  ],
  [
    "siliconflow",
    {
      src: siliconflow,
      glyphSize: "size-4",
      tile: "bg-[#7C3AED]/10 ring-[#7C3AED]/20 dark:bg-[#8B5CF6]/20 dark:ring-[#A78BFA]/30",
    },
  ],
  [
    "edge_tts",
    {
      src: edgeTTS,
      tile: "bg-[#0EA5E9]/10 ring-[#0EA5E9]/20 dark:bg-[#0EA5E9]/18 dark:ring-[#38BDF8]/28",
    },
  ],
  [
    "local_tts",
    {
      src: customTTS,
      glyphSize: "size-[15px]",
      tile: "bg-indigo-500/10 ring-indigo-500/20 dark:bg-indigo-400/16 dark:ring-indigo-400/28",
    },
  ],
  [
    "claude",
    {
      src: claude,
      tile: "bg-[#D97757]/12 ring-[#D97757]/22 dark:bg-[#D97757]/20 dark:ring-[#D97757]/32",
    },
  ],
  [
    "deepseek",
    {
      src: deepseek,
      glyphSize: "size-4",
      tile: "bg-[#4D6BFE]/12 ring-[#4D6BFE]/22 dark:bg-[#4D6BFE]/20 dark:ring-[#6B85FF]/32",
    },
  ],
]);

const fallback: Mark = {
  Icon: Layers,
  color: "text-slate-500 dark:text-slate-400",
  tile: "bg-slate-500/10 ring-slate-500/18 dark:bg-slate-400/14 dark:ring-slate-400/22",
};

export function ChannelMark({ channel }: { channel: string }) {
  const mark = marks.get(channel) ?? fallback;
  const glyphSize = mark.glyphSize ?? "size-3.5";

  return (
    <span
      aria-hidden="true"
      data-channel-mark=""
      className={`pointer-events-none inline-grid size-5 shrink-0 place-items-center rounded-md ring-1 ring-inset ${mark.tile}`}
    >
      {"Icon" in mark ? (
        <mark.Icon className={`${glyphSize} ${mark.color}`} focusable="false" />
      ) : "path" in mark ? (
        <svg
          viewBox="0 0 24 24"
          fill="currentColor"
          className={`${glyphSize} ${mark.color}`}
          focusable="false"
        >
          <path d={mark.path} fillRule={mark.fillRule} clipRule={mark.fillRule} />
        </svg>
      ) : (
        <img src={mark.src} alt="" className={`${glyphSize} object-contain`} />
      )}
    </span>
  );
}
