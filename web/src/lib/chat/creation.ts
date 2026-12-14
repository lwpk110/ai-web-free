import type { UserAsset } from "../../api/client.ts";

export const templates = [
  { title: "会议纪要", text: "根据我提供的会议记录，按已定事项、分歧和待办整理一份[读者]可直接阅读的纪要。列出负责人和期限，缺失项标为待确认。" },
  { title: "方案评估", text: "比较这些方案，重点评估[关注点]。先给推荐结论，再用表格列出适用条件、风险和验证方法。" },
  { title: "视觉概念", text: "围绕[主题]构思三组不同的画面。分别描述主体、构图、光线和色彩，最后输出可用于图像工坊的提示词。" },
  { title: "分镜脚本", text: "为[主题]撰写一份[时长]的分镜脚本。按镜头列出时长、景别、画面、运动与旁白，标注人物和道具的连续性要求。" },
];

export function templateFields(text: string) {
  return [...new Set(Array.from(text.matchAll(/\[([^\[\]\n]{1,32})\]/g), match => match[1]))].slice(0, 12);
}

export function fillTemplate(text: string, fields: Map<string, string>) {
  // 一次替换，不把输入里出现的方括号继续当成变量。
  return text.replace(/\[([^\[\]\n]{1,32})\]/g, (token, key) => fields.get(key)?.trim() || token);
}

export const studios = { image: "图像创作坊", video: "视频工坊", tts: "语音工坊", drama: "短剧画布" };
export type Studio = keyof typeof studios;

export function draftAsset(target: Studio, text: string): UserAsset {
  const now = new Date().toISOString();
  return {
    // 临时草稿没有资产 ID，接收端不会更新用户的收藏或引用次数。
    id: "", type: target === "tts" ? "text" : "prompt", sub_type: target,
    title: text.trim().split("\n")[0].slice(0, 36) || "对话草稿", content: text.trim(), source: "chat",
    is_pinned: false, is_favorite: false, file_size: 0, use_count: 0, created_at: now, updated_at: now,
  };
}
