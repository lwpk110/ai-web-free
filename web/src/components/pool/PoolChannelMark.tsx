import { AudioLines, Cloud, Layers, LayoutGrid, type LucideIcon } from "lucide-react";
import bailian from "./channel-marks/bailian.png";
import chatgpt from "./channel-marks/chatgpt.svg";
import chatgptDark from "./channel-marks/chatgpt-dark.svg";
import claude from "./channel-marks/claude.svg";
import gemini from "./channel-marks/gemini.svg";
import grok from "./channel-marks/grok.svg";
import jimeng from "./channel-marks/jimeng.png";
import metaAI from "./channel-marks/meta-ai.png";
import siliconflow from "./channel-marks/siliconflow.svg";

type Mark =
  | { src: string; darkSrc?: string; accent?: string }
  | { mask: string; color: string }
  | { Icon: LucideIcon; color: string };

const slate = "text-[#64748B] dark:text-[#94A3B8]";
const marks = new Map<string, Mark>([
  ["all", { Icon: LayoutGrid, color: slate }],
  ["chatgpt", { src: chatgpt, darkSrc: chatgptDark, accent: "bg-[#047857]/10 dark:bg-[#047857]/25" }],
  ["grok", { mask: grok, color: "text-[#18181B] dark:text-white" }],
  ["gemini", { src: gemini }],
  ["meta_muse", { src: metaAI, accent: "bg-[#4F46E5]/10 dark:bg-[#4F46E5]/20" }],
  ["jimeng", { src: jimeng, accent: "bg-[#A21CAF]/10 dark:bg-[#A21CAF]/20" }],
  ["dashscope", { src: bailian, accent: "bg-[#C2410C]/10 dark:bg-[#C2410C]/20" }],
  ["siliconflow", { src: siliconflow, accent: "bg-[#4338CA]/10 dark:bg-[#4338CA]/20" }],
  ["edge_tts", { Icon: AudioLines, color: "text-[#0F766E] dark:text-[#5EEAD4]" }],
  ["local_tts", { Icon: Cloud, color: slate }],
  ["claude", { src: claude, accent: "bg-[#B4533A]/10 dark:bg-[#B4533A]/20" }],
]);

const fallback: Mark = { Icon: Layers, color: slate };

export function PoolChannelMark({ channel }: { channel: string }) {
  const mark = marks.get(channel) ?? fallback;
  const size = "size-3.5";

  return (
    <span
      aria-hidden="true"
      className={`pointer-events-none inline-grid size-5 shrink-0 place-items-center rounded ${
        "accent" in mark ? mark.accent ?? "" : ""
      }`}
    >
      {"Icon" in mark ? (
        <mark.Icon className={`${size} ${mark.color}`} focusable="false" />
      ) : "mask" in mark ? (
        <span
          className={`${size} bg-current ${mark.color}`}
          style={{ mask: `url(${JSON.stringify(mark.mask)}) center / contain no-repeat` }}
        />
      ) : (
        <>
          <img src={mark.src} alt="" className={`${size} object-contain ${mark.darkSrc ? "dark:hidden" : ""}`} />
          {mark.darkSrc && (
            <img src={mark.darkSrc} alt="" className={`hidden ${size} object-contain dark:block`} />
          )}
        </>
      )}
    </span>
  );
}
