import {
  fetchMihomoStatus,
  saveMihomoExecutablePath,
  startMihomo,
  type MihomoCandidate,
  type MihomoLaunchStatus,
  type MihomoStatus,
} from "../api/client.ts";

const startupTimeoutMs = 22_000;

export async function waitForMihomo(
  id: string,
  signal: AbortSignal,
  onStatus: (status: Awaited<ReturnType<typeof fetchMihomoStatus>>) => void,
) {
  const result = await startMihomo(id, signal);
  if (!["starting", "controller_ready"].includes(result.launch?.state)) {
    throw new Error(result.launch?.message || "服务未接受启动请求");
  }
  for (;;) {
    const status = await fetchMihomoStatus(signal);
    onStatus(status);
    if (status.mihomo?.reachable) return;
    if (status.launch?.state !== "starting") {
      throw new Error(status.launch?.message || "Mihomo 未就绪，请检查配置或日志");
    }
    await new Promise<void>((resolve) => setTimeout(resolve, 750));
    signal.throwIfAborted();
  }
}

export async function saveAndWaitForMihomo(params: {
  selectedDeployment?: MihomoCandidate;
  inputPath: string;
  canSelect: boolean;
  signal: AbortSignal;
  onSaved?: (launch: MihomoLaunchStatus) => void;
  onStatus: (status: Awaited<ReturnType<typeof fetchMihomoStatus>>) => void;
}) {
  const { selectedDeployment, inputPath, canSelect, signal, onSaved, onStatus } = params;
  const trimmedInput = inputPath.trim();
  const needsSave =
    Boolean(trimmedInput) &&
    canSelect &&
    (!selectedDeployment || selectedDeployment.path.toLowerCase() !== trimmedInput.toLowerCase());

  let targetId = selectedDeployment?.id ?? "";
  if (needsSave) {
    const saved = await saveMihomoExecutablePath(trimmedInput);
    if (saved.launch) {
      onSaved?.(saved.launch);
      targetId = saved.launch.selected_id || targetId;
      if (!saved.launch.can_start && saved.launch.state !== "controller_ready") {
        throw new Error(saved.launch.message || "路径已保存，但当前尚不能启动 Mihomo");
      }
    }
  }
  if (!targetId) {
    throw new Error("请先填写或选择可信 Mihomo 可执行文件路径");
  }
  await waitForMihomo(targetId, signal, onStatus);
}

export interface MihomoStartControlState {
  isRunning: boolean;
  disabled: boolean;
  needsSaveBeforeStart: boolean;
  reason: string;
}

export function getMihomoStartControlState(params: {
  mihomoStatus: MihomoStatus | null;
  mihomoLaunch: MihomoLaunchStatus | null;
  selectedDeployment?: MihomoCandidate;
  mihomoPathInput: string;
  mihomoStatusError: string;
  checkingMihomo: boolean;
  startingMihomo: boolean;
  selectingMihomo: boolean;
}): MihomoStartControlState {
  const {
    mihomoStatus,
    mihomoLaunch,
    selectedDeployment,
    mihomoPathInput,
    mihomoStatusError,
    checkingMihomo,
    startingMihomo,
    selectingMihomo,
  } = params;

  if (startingMihomo) {
    return { isRunning: false, disabled: true, needsSaveBeforeStart: false, reason: "正在启动并等待控制器就绪…" };
  }
  if (selectingMihomo) {
    return { isRunning: false, disabled: true, needsSaveBeforeStart: false, reason: "正在校验并保存可执行文件路径…" };
  }
  if (checkingMihomo) {
    return { isRunning: false, disabled: true, needsSaveBeforeStart: false, reason: "正在检测 Mihomo 状态…" };
  }
  if (mihomoStatus?.reachable || mihomoLaunch?.state === "controller_ready") {
    return { isRunning: true, disabled: true, needsSaveBeforeStart: false, reason: "" };
  }
  if (mihomoStatusError) {
    return { isRunning: false, disabled: true, needsSaveBeforeStart: false, reason: "请先点击「检测 Mihomo 状态」刷新状态" };
  }
  if (!mihomoLaunch?.supported) {
    return {
      isRunning: false,
      disabled: true,
      needsSaveBeforeStart: false,
      reason: mihomoLaunch?.message || "当前环境不支持本机一键启动",
    };
  }
  if (mihomoLaunch.state === "process_controller_unreachable") {
    return {
      isRunning: false,
      disabled: true,
      needsSaveBeforeStart: false,
      reason: mihomoLaunch.message || "Mihomo 控制器端口已被占用或进程无响应",
    };
  }
  if (mihomoStatus && !mihomoStatus.config_exists) {
    return {
      isRunning: false,
      disabled: true,
      needsSaveBeforeStart: false,
      reason: "配置文件尚未生成，请先在下方拉取订阅并生成配置",
    };
  }

  const trimmedInput = mihomoPathInput.trim();
  const hasUnsavedInput =
    Boolean(trimmedInput) &&
    mihomoLaunch.can_select &&
    (!selectedDeployment || selectedDeployment.path.toLowerCase() !== trimmedInput.toLowerCase());

  if (mihomoLaunch.can_start && selectedDeployment) {
    return {
      isRunning: false,
      disabled: false,
      needsSaveBeforeStart: hasUnsavedInput,
      reason: "",
    };
  }

  if (hasUnsavedInput && (mihomoLaunch.state === "not_found" || mihomoLaunch.state === "not_running")) {
    return {
      isRunning: false,
      disabled: false,
      needsSaveBeforeStart: true,
      reason: "",
    };
  }

  return {
    isRunning: false,
    disabled: true,
    needsSaveBeforeStart: false,
    reason: mihomoLaunch.message || "请先填写并保存本机 Mihomo 可执行文件路径",
  };
}

export function formatMihomoDiagnostic(rawError?: string): { summary: string; detail: string } | null {
  const detail = (rawError || "").trim();
  if (!detail) return null;
  const lower = detail.toLowerCase();
  if (
    lower.includes("actively refused") ||
    lower.includes("connection refused") ||
    lower.includes("目标计算机积极拒绝")
  ) {
    return { summary: "本地控制器端口未监听（连接被拒绝）", detail };
  }
  if (lower.includes("timeout") || lower.includes("deadline exceeded")) {
    return { summary: "连接 Mihomo 控制器超时", detail };
  }
  if (lower.includes("http 401") || lower.includes("http 403") || lower.includes("unauthorized")) {
    return { summary: "控制器鉴权失败，请检查 Controller Secret", detail };
  }
  return { summary: "无法连接到 Mihomo 控制器", detail };
}

export function mihomoStartupSignal() {
  return AbortSignal.timeout(startupTimeoutMs);
}
