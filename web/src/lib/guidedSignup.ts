import type { GuidedSignupTask } from "../api/client";

/** 轮询注册任务状态的间隔。 */
export const GUIDED_SIGNUP_POLL_INTERVAL_MS = 1500;
/** 自动生成的默认密码长度。 */
export const GUIDED_SIGNUP_PASSWORD_LENGTH = 20;
/** 进入「等待本人完成」后多久仍没有预填，才提示本人手动输入邮箱。 */
export const GUIDED_SIGNUP_PREFILL_GRACE_MS = 15000;

/** 引导式注册的阶段 key，与后端 `internal/provider/signup.go` 的常量保持一致。 */
export const GUIDED_SIGNUP_PHASES = {
  openSignup: "open_signup",
  prefillEmail: "prefill_email",
  waitHuman: "wait_human",
  extractCredentials: "extract_credentials",
  verifyPool: "verify_pool",
} as const;

/** 进度阶段的先后顺序（里程碑 prefill_email 不在停留阶段之列）。 */
const PROGRESS_PHASES = [
  GUIDED_SIGNUP_PHASES.openSignup,
  GUIDED_SIGNUP_PHASES.waitHuman,
  GUIDED_SIGNUP_PHASES.extractCredentials,
  GUIDED_SIGNUP_PHASES.verifyPool,
] as const;

const RESULT_STEP = "result";

export type GuidedSignupStepState =
  | "pending"
  | "current"
  | "done"
  | "attention"
  | "failed"
  | "cancelled";

export interface GuidedSignupStepView {
  key: string;
  label: string;
  hint: string;
  state: GuidedSignupStepState;
  /** 失败原因、测活结果等补充说明。 */
  detail?: string;
}

interface StepDefinition {
  key: string;
  label: string;
  hint: string;
}

const STEP_DEFINITIONS: StepDefinition[] = [
  {
    key: GUIDED_SIGNUP_PHASES.openSignup,
    label: "打开注册页",
    hint: "启动可见的 Chrome 并打开 x.ai 官方注册页",
  },
  {
    key: GUIDED_SIGNUP_PHASES.prefillEmail,
    label: "预填邮箱",
    hint: "程序会选中「使用邮箱注册」并填入邮箱，不会点击提交按钮",
  },
  {
    key: GUIDED_SIGNUP_PHASES.waitHuman,
    label: "等待本人完成",
    hint: "人机验证与邮箱验证由你在浏览器里完成",
  },
  {
    key: GUIDED_SIGNUP_PHASES.extractCredentials,
    label: "提取凭据",
    hint: "注册完成后读取登录 Cookie 并关闭浏览器",
  },
  {
    key: GUIDED_SIGNUP_PHASES.verifyPool,
    label: "校验入池",
    hint: "测活账号，并把邮箱、密码与 Cookie 写入 Grok 号池",
  },
  { key: RESULT_STEP, label: "完成", hint: "" },
];

// 去掉容易看错的 0/O/1/l/I：密码可能需要在另一台设备上照着输入。
const PASSWORD_LOWER = "abcdefghijkmnpqrstuvwxyz";
const PASSWORD_UPPER = "ABCDEFGHJKLMNPQRSTUVWXYZ";
const PASSWORD_DIGITS = "23456789";
const PASSWORD_ALPHABET = PASSWORD_LOWER + PASSWORD_UPPER + PASSWORD_DIGITS;

function defaultRandomBytes(count: number): Uint8Array {
  return globalThis.crypto.getRandomValues(new Uint8Array(count));
}

/** 生成默认密码：大小写字母与数字各至少一位，不含 |、换行等会破坏卡密行格式的字符。 */
export function generateSignupPassword(
  length = GUIDED_SIGNUP_PASSWORD_LENGTH,
  randomBytes: (count: number) => Uint8Array = defaultRandomBytes
): string {
  const safeLength = Math.max(12, Math.floor(length) || GUIDED_SIGNUP_PASSWORD_LENGTH);
  const bytes = randomBytes(safeLength * 2);
  const chars = [
    PASSWORD_LOWER[bytes[0] % PASSWORD_LOWER.length],
    PASSWORD_UPPER[bytes[1] % PASSWORD_UPPER.length],
    PASSWORD_DIGITS[bytes[2] % PASSWORD_DIGITS.length],
  ];
  for (let index = chars.length; index < safeLength; index++) {
    chars.push(PASSWORD_ALPHABET[bytes[index] % PASSWORD_ALPHABET.length]);
  }
  // Fisher–Yates 洗牌，避免前三位固定为「小写、大写、数字」。
  for (let index = chars.length - 1; index > 0; index--) {
    const swapIndex = bytes[safeLength + index] % (index + 1);
    [chars[index], chars[swapIndex]] = [chars[swapIndex], chars[index]];
  }
  return chars.join("");
}

const SIGNUP_EMAIL_PATTERN = /^[^\s@|#]+@[^\s@|#]+\.[^\s@|#]{2,}$/u;
// C0 / C1 控制字符，与 Go 侧 unicode.IsControl 的范围一致。
const CONTROL_CHAR_PATTERN = /[\u0000-\u001f\u007f-\u009f]/u;

/** 与后端校验规则一致：返回第一条错误文案，校验通过返回 null。 */
export function validateGuidedSignupInput(input: { email: string; password: string }): string | null {
  const email = input.email.trim();
  if (!email) return "请填写你本人的邮箱地址";
  // \s 已覆盖不换行空格等 Unicode 空白；再单独拦下其余控制字符。
  if (email.length > 254 || CONTROL_CHAR_PATTERN.test(email) || !SIGNUP_EMAIL_PATTERN.test(email)) {
    return "邮箱格式无效，请填写你本人可正常收信的邮箱地址";
  }
  const password = input.password;
  if (!password) return "请提供登录密码（可使用自动生成的密码）";
  if (password !== password.trim()) return "密码首尾不能包含空白字符";
  if (password.includes("|") || CONTROL_CHAR_PATTERN.test(password)) {
    return "密码不能包含 | 、换行或控制字符";
  }
  const length = Array.from(password).length;
  if (length < 8 || length > 128) return "密码长度需在 8 到 128 位之间";
  return null;
}

export function isGuidedSignupTaskActive(task: GuidedSignupTask | null | undefined): boolean {
  return Boolean(task && (task.status === "running" || task.status === "cancelling"));
}

function lastProgressIndex(task: GuidedSignupTask): number {
  let reached = -1;
  for (let index = task.phases?.length - 1; index >= 0 && reached < 0; index--) {
    reached = PROGRESS_PHASES.indexOf(
      task.phases[index]?.phase as (typeof PROGRESS_PHASES)[number]
    );
  }
  // 时间线与当前阶段正常情况下同步更新；取二者较靠后者，避免快照短暂不一致时步骤条回退。
  const current = PROGRESS_PHASES.indexOf(task.phase as (typeof PROGRESS_PHASES)[number]);
  return Math.max(0, reached, current);
}

/** 首次进入「等待本人完成」的时间戳；无法得知时返回 NaN。 */
function waitingOnHumanSinceMs(task: GuidedSignupTask): number {
  for (const event of task.phases ?? []) {
    if (event?.phase === GUIDED_SIGNUP_PHASES.waitHuman) {
      return Date.parse(event.at || "");
    }
  }
  return Number.NaN;
}

/** 由任务快照推导步骤条：每个步骤处于 待处理 / 进行中 / 已完成 / 需留意 / 失败 / 已取消 之一。 */
export function deriveGuidedSignupSteps(
  task: GuidedSignupTask | null | undefined,
  nowMs = Date.now()
): GuidedSignupStepView[] {
  const steps: GuidedSignupStepView[] = STEP_DEFINITIONS.map((definition) => ({
    ...definition,
    state: "pending",
  }));
  if (!task) {
    steps[0].state = "current";
    return steps;
  }

  const settled = !isGuidedSignupTaskActive(task);
  const current = lastProgressIndex(task);
  for (let index = 0; index < PROGRESS_PHASES.length; index++) {
    const step = steps.find((item) => item.key === PROGRESS_PHASES[index]);
    if (!step) continue;
    if (index < current) {
      step.state = "done";
    } else if (index === current) {
      if (task.status === "completed") step.state = "done";
      else if (task.status === "failed") step.state = "failed";
      else if (task.status === "cancelled") step.state = "cancelled";
      else step.state = "current";
    }
  }

  // 预填是里程碑：没发生且流程已经走到「等待本人完成」时，提示本人手动输入邮箱。
  const prefill = steps.find((item) => item.key === GUIDED_SIGNUP_PHASES.prefillEmail);
  if (prefill) {
    if (task.email_prefilled) {
      prefill.state = "done";
    } else if (settled || current >= 1) {
      // 刚进入「等待本人完成」时页面可能还在加载，预填会在几秒内发生：留出宽限期再提示，避免误报。
      const sinceMs = waitingOnHumanSinceMs(task) || Date.parse(task.created_at || "");
      const withinGrace =
        !settled && Number.isFinite(sinceMs) && nowMs - sinceMs < GUIDED_SIGNUP_PREFILL_GRACE_MS;
      if (!withinGrace) {
        prefill.state = "attention";
        prefill.hint = "未能自动预填：请点「使用邮箱注册」后手动输入邮箱";
      }
    }
  }

  const result = steps.find((item) => item.key === RESULT_STEP);
  if (result) {
    if (!settled) {
      result.state = "pending";
    } else if (task.status === "completed") {
      result.state = "done";
      result.label = "注册完成";
      result.detail = task.probe
        ? task.probe.ok
          ? `测活通过${task.probe.latency_ms ? `（${task.probe.latency_ms}ms）` : ""}`
          : `账号已入池，但测活未通过：${task.probe.message || task.probe.status || "未知原因"}`
        : "";
    } else if (task.status === "failed") {
      result.state = "failed";
      result.label = "注册失败";
      result.detail = task.error || "";
    } else {
      result.state = "cancelled";
      result.label = "已取消";
      result.detail = task.error || "";
    }
  }
  return steps;
}

/** 距任务超时的倒计时（mm:ss），仅用于提示本人还剩多少时间。 */
export function formatGuidedSignupCountdown(expiresAt: string | undefined, nowMs = Date.now()): string {
  if (!expiresAt) return "";
  const remaining = Date.parse(expiresAt) - nowMs;
  if (!Number.isFinite(remaining) || remaining <= 0) return "00:00";
  const totalSeconds = Math.floor(remaining / 1000);
  const minutes = String(Math.floor(totalSeconds / 60)).padStart(2, "0");
  const seconds = String(totalSeconds % 60).padStart(2, "0");
  return `${minutes}:${seconds}`;
}
