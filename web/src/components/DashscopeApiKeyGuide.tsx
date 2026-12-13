import React from "react";
import { ExternalLink, KeyRound } from "lucide-react";

export const DASHSCOPE_API_KEY_URL = "https://bailian.console.aliyun.com/?apiKey=1";
export const DASHSCOPE_WORKSPACE_MODELS_URL = "https://bailian.console.aliyun.com/settings/workspace";

const STEPS: React.ReactNode[] = [
  "点击右侧按钮，用阿里云账号登录百炼控制台",
  "进入 API-KEY 管理页（如未自动打开，可从控制台右上角菜单进入 API-KEY）",
  "点击「创建 API-KEY」，选择业务空间后复制生成的 sk-... 密钥",
  <>
    若 Key 属于子业务空间：由超级管理员在
    <a
      href={DASHSCOPE_WORKSPACE_MODELS_URL}
      target="_blank"
      rel="noopener noreferrer"
      className="inline-flex items-center gap-0.5 mx-0.5 text-blue-500 hover:underline"
    >
      业务空间管理
      <ExternalLink size={9} />
    </a>
    →「模型列表」中打开所需模型的「模型调用」开关（默认业务空间无需此步）；导入后也可在账号详情中直接勾选开通
  </>,
  "粘贴到下方输入框；如需指定业务空间，可写成 sk-...#workspaceId",
];

export const DashscopeApiKeyGuide: React.FC = () => (
  <div className="p-3 rounded-xl border border-blue-500/25 bg-blue-500/5 space-y-2 text-xs">
    <div className="flex flex-wrap items-center justify-between gap-2">
      <span className="font-semibold text-blue-600 dark:text-blue-400 flex items-center gap-1.5">
        <KeyRound size={13} />
        <span>获取阿里云百炼 API Key</span>
      </span>
      <a
        href={DASHSCOPE_API_KEY_URL}
        target="_blank"
        rel="noopener noreferrer"
        className="inline-flex items-center gap-1 px-3 py-1 rounded-lg bg-blue-600 hover:bg-blue-700 text-white font-medium"
      >
        <span>打开 API-KEY 管理页</span>
        <ExternalLink size={11} />
      </a>
    </div>
    <ol className="list-decimal pl-4 space-y-0.5 text-[11px] z-text-muted leading-relaxed">
      {STEPS.map((step, i) => (
        <li key={i}>{step}</li>
      ))}
    </ol>
  </div>
);
