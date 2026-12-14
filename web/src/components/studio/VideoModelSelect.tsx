import * as Select from "@radix-ui/react-select";
import { Check, ChevronDown, ChevronUp } from "lucide-react";
import type { VideoModelInfo } from "../../api/client";
import { partitionVideoModelGroups } from "../../lib/videoChannelModels";
import { ChannelMark } from "../branding/ChannelMark";

export function VideoModelSelect({
  id,
  value,
  models = [],
  loading = false,
  onValueChange,
}: {
  id: string;
  value: string;
  models?: VideoModelInfo[];
  loading?: boolean;
  onValueChange: (model: string) => void;
}) {
  const { availableGroups, availableModels } = partitionVideoModelGroups(models);
  const selectedMeta = models.find((m) => m.id === value);
  const selectedLabel = selectedMeta
    ? `${selectedMeta.name || selectedMeta.id}${selectedMeta.available === false ? " (未配置)" : ""}`
    : value
      ? value
      : availableModels.length === 0
        ? loading
          ? "正在加载可用视频模型..."
          : "暂无可用视频模型"
        : "请选择视频模型";

  return (
    <Select.Root
      value={value || undefined}
      onValueChange={onValueChange}
      disabled={availableModels.length === 0}
    >
      <Select.Trigger
        id={id}
        title={selectedLabel}
        className="flex w-full min-w-0 items-center gap-1.5 rounded-xl p-input px-2.5 py-2 text-left text-xs z-text focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-primary disabled:opacity-60 disabled:cursor-not-allowed"
      >
        <ChannelMark channel={selectedMeta?.provider ?? ""} />
        <span className="min-w-0 flex-1 truncate">
          <Select.Value placeholder={selectedLabel}>{selectedLabel}</Select.Value>
        </span>
        <Select.Icon asChild>
          <ChevronDown className="size-3.5 shrink-0 z-text-muted" aria-hidden="true" />
        </Select.Icon>
      </Select.Trigger>
      <Select.Portal>
        <Select.Content
          position="popper"
          align="start"
          sideOffset={4}
          collisionPadding={8}
          className="z-50 w-(--radix-select-trigger-width) max-h-(--radix-select-content-available-height) max-w-(--radix-select-content-available-width) overflow-hidden rounded-xl border z-border p-card z-text text-xs shadow-lg"
        >
          <Select.ScrollUpButton className="grid place-items-center py-1">
            <ChevronUp size={14} />
          </Select.ScrollUpButton>
          <Select.Viewport className="p-1">
            {availableGroups.map(({ channel, label, models: groupModels }) => (
              <Select.Group
                key={channel}
                className="not-first:mt-1 not-first:border-t not-first:z-border"
              >
                <Select.Label className="px-2 pb-1 pt-1.5 text-[10px] font-semibold z-text-muted">
                  {label}
                </Select.Label>
                {groupModels.map((item) => (
                  <Select.Item
                    key={item.id}
                    value={item.id}
                    className="flex min-w-0 select-none items-center gap-1.5 rounded-lg px-2 py-1.5 outline-none data-[highlighted]:bg-muted data-[highlighted]:text-foreground data-[state=checked]:font-semibold data-[disabled]:opacity-50"
                  >
                    <ChannelMark channel={channel} />
                    <span className="min-w-0 flex-1 wrap-anywhere">
                      <Select.ItemText>{item.name || item.id}</Select.ItemText>
                    </span>
                    <span
                      className="grid size-3.5 shrink-0 place-items-center text-primary"
                      aria-hidden="true"
                    >
                      <Select.ItemIndicator>
                        <Check size={14} />
                      </Select.ItemIndicator>
                    </span>
                  </Select.Item>
                ))}
              </Select.Group>
            ))}
          </Select.Viewport>
          <Select.ScrollDownButton className="grid place-items-center py-1">
            <ChevronDown size={14} />
          </Select.ScrollDownButton>
        </Select.Content>
      </Select.Portal>
    </Select.Root>
  );
}
