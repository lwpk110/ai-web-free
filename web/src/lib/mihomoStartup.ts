import { fetchMihomoStatus, startMihomo } from "../api/client.ts";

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

export function mihomoStartupSignal() {
  return AbortSignal.timeout(startupTimeoutMs);
}
