import * as Select from "@radix-ui/react-select";
import { Check, ChevronDown, ChevronUp } from "lucide-react";
import { ChannelMark } from "../branding/ChannelMark";

const modelGroups = [
  {
    channel: "siliconflow",
    label: "智谱 / 硅基流动 CogVideoX (官方SLA · 免费额度)",
    models: [
      ["THUDM/CogVideoX-5b", "THUDM/CogVideoX-5b (50亿参数 · 商业级文生视频)"],
      ["THUDM/CogVideoX-2b", "THUDM/CogVideoX-2b (轻量极速版 · 5秒快速成片)"],
    ],
  },
  {
    channel: "meta_muse",
    label: "Meta AI Muse (原生音视频协同 · 逆向号池)",
    models: [
      ["muse-video", "Meta AI Muse (音画一体 · 自带环境音与配乐)"],
      ["muse-talk", "Meta MuseTalk (角色数字人对白 · 精确口型驱动)"],
    ],
  },
  {
    channel: "jimeng",
    label: "字节即梦 AI (Seedance · 电影级)",
    models: [["jimeng-video-2.0", "字节即梦 2.0 (每日积分 · 复杂运动运镜)"]],
  },
  {
    channel: "gemini",
    label: "Google Gemini / Flow (Veo 2 / Veo 3)",
    models: [
      ["veo-3", "Google Veo 3 (Flow / Gemini Pro 旗舰视频)"],
      ["veo-3-fast", "Google Veo 3 Fast (极速出片)"],
      ["veo-2", "Google Veo 2 (物理一致性稳定版)"],
      ["veo-3-flow", "Google Flow Veo 3 (Labs 专属)"],
      ["veo-2-flow", "Google Flow Veo 2 (Labs 专属)"],
    ],
  },
] as const;

export function VideoModelSelect({ id, value, onValueChange }: {
  id: string;
  value: string;
  onValueChange: (model: string) => void;
}) {
  const group = modelGroups.find(({ models }) => models.some(([model]) => model === value));
  const label = group?.models.find(([model]) => model === value)?.[1] ?? value;

  return (
    <Select.Root value={value} onValueChange={onValueChange}>
      <Select.Trigger
        id={id}
        title={label}
        className="flex w-full min-w-0 items-center gap-1.5 rounded-xl p-input px-2.5 py-2 text-left text-xs z-text focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary"
      >
        <ChannelMark channel={group?.channel ?? ""} />
        <span className="min-w-0 flex-1 truncate"><Select.Value>{label}</Select.Value></span>
        <Select.Icon asChild><ChevronDown className="size-3.5 shrink-0 z-text-muted" aria-hidden="true" /></Select.Icon>
      </Select.Trigger>
      <Select.Portal>
        <Select.Content
          position="popper"
          align="start"
          sideOffset={4}
          collisionPadding={8}
          className="z-50 w-(--radix-select-trigger-width) max-h-(--radix-select-content-available-height) max-w-(--radix-select-content-available-width) overflow-hidden rounded-xl border z-border p-card z-text text-xs shadow-lg"
        >
          <Select.ScrollUpButton className="grid place-items-center py-1"><ChevronUp size={14} /></Select.ScrollUpButton>
          <Select.Viewport className="p-1">
            {modelGroups.map(({ channel, label, models }) => (
              <Select.Group key={channel} className="not-first:mt-1 not-first:border-t not-first:z-border">
                <Select.Label className="px-2 pb-1 pt-1.5 text-[10px] font-semibold z-text-muted">{label}</Select.Label>
                {models.map(([model, name]) => (
                  <Select.Item
                    key={model}
                    value={model}
                    className="flex min-w-0 select-none items-center gap-1.5 rounded-lg px-2 py-1.5 outline-none data-[highlighted]:bg-muted data-[highlighted]:text-foreground data-[state=checked]:font-semibold data-[disabled]:opacity-50"
                  >
                    <ChannelMark channel={channel} />
                    <span className="min-w-0 flex-1 wrap-anywhere"><Select.ItemText>{name}</Select.ItemText></span>
                    <span className="grid size-3.5 shrink-0 place-items-center text-primary" aria-hidden="true">
                      <Select.ItemIndicator><Check size={14} /></Select.ItemIndicator>
                    </span>
                  </Select.Item>
                ))}
              </Select.Group>
            ))}
          </Select.Viewport>
          <Select.ScrollDownButton className="grid place-items-center py-1"><ChevronDown size={14} /></Select.ScrollDownButton>
        </Select.Content>
      </Select.Portal>
    </Select.Root>
  );
}
