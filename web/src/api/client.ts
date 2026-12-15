import type { ChatCatalogItem, ChatSource } from "../lib/chat/selection";

const ADMIN_TOKEN_STORAGE_KEY = "ai_web_free_admin_token";

export class AdminUnauthorizedError extends Error {
  constructor(message = "管理端已启用 ADMIN_TOKEN 保护，请先解锁") {
    super(message);
    this.name = "AdminUnauthorizedError";
  }
}

export function getStoredAdminToken(): string {
  try {
    return window.sessionStorage.getItem(ADMIN_TOKEN_STORAGE_KEY) || "";
  } catch {
    return "";
  }
}

// 同一文档写入 sessionStorage 不会触发 storage 事件。订阅者自行读取当前身份。
const adminListeners = new Set<() => void>();
export function subscribeAdminIdentity(notify: () => void) {
  adminListeners.add(notify);
  return () => { adminListeners.delete(notify); };
}

export function setStoredAdminToken(token: string): void {
  try {
    const trimmed = token.trim();
    if (trimmed) {
      window.sessionStorage.setItem(ADMIN_TOKEN_STORAGE_KEY, trimmed);
    } else {
      window.sessionStorage.removeItem(ADMIN_TOKEN_STORAGE_KEY);
    }
  } catch {
    return;
  }
  adminListeners.forEach(notify => notify());
  invalidateAllAdminReadCaches();
}

interface CachedReadEntry<T> {
  value?: T;
  expiresAt: number;
  inFlight?: Promise<T>;
}

const allReadCaches = new Set<{ clear: () => void }>();

export function invalidateAllAdminReadCaches(): void {
  allReadCaches.forEach((c) => c.clear());
}

function createIdentityReadCache<T>(ttlMs: number, loader: () => Promise<T>) {
  const byToken = new Map<string, CachedReadEntry<T>>();
  const handle = {
    clear: () => byToken.clear(),
    get: (): Promise<T> => {
      const token = getStoredAdminToken();
      const now = Date.now();
      const entry = byToken.get(token);
      if (entry) {
        if (entry.value !== undefined && now < entry.expiresAt) {
          return Promise.resolve(entry.value);
        }
        if (entry.inFlight) {
          return entry.inFlight;
        }
      }
      const next: CachedReadEntry<T> = { expiresAt: 0 };
      const promise = loader().then(
        (val) => {
          if (byToken.get(token) === next) {
            next.value = val;
            next.expiresAt = Date.now() + ttlMs;
            next.inFlight = undefined;
          }
          return val;
        },
        (err) => {
          if (byToken.get(token) === next) {
            byToken.delete(token);
          }
          throw err;
        },
      );
      next.inFlight = promise;
      byToken.set(token, next);
      return promise;
    },
    invalidate: () => byToken.clear(),
  };
  allReadCaches.add(handle);
  return handle;
}

if (typeof window !== "undefined" && typeof window.addEventListener === "function") {
  window.addEventListener("admin-unauthorized", invalidateAllAdminReadCaches);
  window.addEventListener("pool-updated", invalidateAllAdminReadCaches);
  window.addEventListener("proxy-updated", invalidateAllAdminReadCaches);
}

function buildAdminHeaders(extra?: HeadersInit): Headers {
  const headers = new Headers(extra);
  const token = getStoredAdminToken();
  if (token) {
    headers.set("X-Admin-Token", token);
  }
  return headers;
}

async function adminFetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
  const res = await fetch(input, {
    ...init,
    headers: buildAdminHeaders(init?.headers),
  });
  if (res.status === 401) {
    invalidateAllAdminReadCaches();
    if (typeof window !== "undefined") {
      window.dispatchEvent(new Event("admin-unauthorized"));
    }
    throw new AdminUnauthorizedError();
  }
  return res;
}

export interface ChannelTag {
  key: string;
  label: string;
  category: "cost" | "auth" | "feature" | "reliability";
  variant: "default" | "success" | "warning" | "purple" | "cyan";
  icon?: string;
  tooltip?: string;
}

export interface ProviderDescriptor {
  id: string;
  name: string;
  vendor: string;
  status: "enabled" | "planned" | "disabled" | string;
  version: string;
  description: string;
  supported_account_types: string[];
  credential_formats: string[];
  capabilities: string[];
  supported_capabilities?: string[];
  featured_models?: string[];
  image_models?: string[];
  tags?: ChannelTag[];
  cost_type?: string;
  auth_type?: string;
  stats?: PoolStats;
  available?: boolean;
  chat_capable?: number;
  image_capable?: number;
  video_capable?: number;
  unavailable_reason?: string;
  image_unavailable_reason?: string;
}

export interface VoiceDescriptor {
  id: string;
  name: string;
  provider: string;
  category: string;
  gender: "female" | "male" | "unknown";
  locale?: string;
  sample_text: string;
  tags: string[];
  preview_url?: string;
  available?: boolean;
  cached_local?: boolean;
  status_reason?: string;
}

export interface TTSProviderSummary {
  available: boolean;
  configured?: boolean;
  endpoint?: string;
  healthy?: boolean;
  zero_config?: boolean;
  active?: number;
  retired?: boolean;
  last_error?: string;
  reason?: string;
}

export interface VoicesCatalogResponse {
  voices: VoiceDescriptor[];
  total: number;
  available_total?: number;
  cached_local_total?: number;
  providers?: Record<string, TTSProviderSummary>;
}

export interface SynthesizeSpeechMeta {
  blob: Blob;
  provider: string;
  voice: string;
  fallback: boolean;
  fallbackReason?: string;
}

export interface PullLocalVoicesResult {
  catalog_saved: boolean;
  catalog_total: number;
  available_total: number;
  edge_live_synced: number;
  pulled_samples: number;
  already_cached: number;
  failed_samples: number;
  cached_total: number;
  errors?: string[];
  providers?: Record<string, TTSProviderSummary>;
}

export interface VideoTask {
  task_id: string;
  vid_id?: string;
  account_email?: string;
  provider: string;
  model: string;
  prompt: string;
  image_url?: string;
  audio_url?: string;
  duration: number;
  aspect_ratio?: string;
  resolution?: string;
  status: "PENDING" | "RUNNING" | "SUCCEEDED" | "FAILED";
  progress: number;
  video_url?: string;
  local_url?: string;
  storage_url?: string;
  cover_path?: string;
  width?: number;
  height?: number;
  duration_sec?: number;
  file_size?: number;
  error_msg?: string;
  upstream_session_id?: string;
  upstream_msg_id?: string;
  upstream_seq?: number;
  upstream_asset_path?: string;
  upstream_asset_url?: string;
  expected_bytes?: number;
  upstream_meta?: string;
  parent_task_id?: string;
  root_task_id?: string;
  revision?: number;
  project_id?: string;
  project_title?: string;
  role_name?: string;
  shot_index?: number;
  source?: string;
  batch_id?: string;
  derived_from?: string[];
  series_id?: string;
  episode_id?: string;
  shot_id?: string;
  muse_binding_id?: string;
  muse_session_role?: "master" | "sidechat" | "legacy" | string;
  muse_workspace_dir?: string;
  created_at: string;
  completed_at?: string;
}

export interface VideoModelInfo {
  id: string;
  name: string;
  provider: string;
  description: string;
  max_duration: number;
  resolutions: string[];
  aspect_ratios?: string[];
  supports_i2v: boolean;
  supports_a2v: boolean;
  is_free_tier: boolean;
  available?: boolean;
  tag: string;
}

export interface PoolStats {
  total: number;
  active: number;
  pending: number;
  expired: number;
  rate_limited: number;
  image_limited: number;
  disabled: number;
  banned: number;
  standby?: number;
  free_count: number;
  noauth_count: number;
  puid_count: number;
  temp_count: number;
  total_calls: number;
  failed_calls: number;
}

export interface ProviderSummary {
  descriptor: ProviderDescriptor;
  stats: PoolStats;
}

export interface ProxySummary {
  total: number;
  /** 调度口径：在调度池内（active）的节点数，含未检测与测活异常的节点，不等同于「在线可用」。 */
  active: number;
  cooling: number;
  disabled?: number;
  /** 测活口径：已启用、未熔断且最近一次测活通过的节点数（真正的「在线可用」）。 */
  healthy?: number;
  /** 测活口径：已启用、未熔断但从未测活的节点数。 */
  unchecked?: number;
  /** 测活口径：已启用、未熔断但最近一次测活失败的节点数。 */
  failed?: number;
}

export interface ProxyProfileSummary {
  profile: string;
  label: string;
  total: number;
  enabled_total?: number;
  manual_count?: number;
  clash_count: number;
  builtin?: boolean;
}

export interface ProxyBreakerPolicy {
  fail_threshold: number;
  cooldown_sec: number;
  backoff_enabled: boolean;
  max_cooldown_sec: number;
  single_node_protect: boolean;
  probe_url: string;
  probe_timeout_sec: number;
}

export interface ProxyProbeDetail {
  latency_ms: number;
  status_code?: number;
  exit_ip?: string;
  detected_region?: string;
  waf_blocked?: boolean;
}

export interface MihomoStatus {
  reachable: boolean;
  api_url: string;
  version?: string;
  meta?: boolean;
  config_path?: string;
  config_exists: boolean;
  config_updated_at?: string;
  checked_at: string;
  error?: string;
}

export interface MihomoCandidate {
  id: string;
  path: string;
  source?: string;
}

export interface MihomoLaunchStatus {
  state: string;
  supported: boolean;
  executable?: string;
  custom_path?: string;
  config_path?: string;
  working_dir?: string;
  can_start: boolean;
  candidates?: MihomoCandidate[];
  selected_id?: string;
  can_select: boolean;
  select_reason?: string;
  message?: string;
  checked_at: string;
}

export interface BoundAccountBrief {
  id: string;
  email: string;
  provider: string;
  status: string;
}

export interface ClashMappedPort {
  port: number;
  proxy_url: string;
  node_name: string;
  region: string;
  protocol: string;
  server?: string;
}

export interface ClashSyncResult {
  target_profile: string;
  total_parsed: number;
  filtered_out: number;
  mapped_count: number;
  start_port: number;
  end_port: number;
  mapped_nodes: ClashMappedPort[];
  config_path?: string;
  config_written: boolean;
  mihomo_reloaded: boolean;
  reload_method?: string;
  reload_warning?: string;
  interface_name?: string;
  tun_bypass_active?: boolean;
  tun_bypass_notice?: string;
  generated_config?: string;
  synced_at: string;
}

export interface ClashConfigSummary {
  sub_configured: boolean;
  sub_url_masked?: string;
  target_profile: string;
  listen_host: string;
  start_port: number;
  max_ports: number;
  exclude_regex: string;
  priority_regions: string;
  config_path: string;
  mihomo_api_url: string;
  mihomo_secret_configured?: boolean;
  sync_interval_hours?: number;
  last_sync?: ClashSyncResult | null;
}

export interface ProxyNodeStatus {
  id?: string;
  url: string;
  profile?: string;
  node_name?: string;
  region?: string;
  source?: string;
  port?: number;
  protocol?: string;
  remark?: string;
  enabled?: boolean;
  exit_ip?: string;
  detected_region?: string;
  /** 调度状态：active 仅表示在调度池内（含未检测 / 测活异常），cooling=熔断冷却，disabled=停用。 */
  status: "active" | "cooling" | "disabled" | "unknown" | string;
  /** 测活健康状态：healthy=最近测活通过 / failed=最近测活失败 / unchecked=从未测活。 */
  health?: "healthy" | "failed" | "unchecked" | string;
  /** 是否在当前运行 Profile 的内存调度池中（false 时失败计数不可用，测活结果来自持久化记录）。 */
  in_runtime_pool?: boolean;
  waf_blocked?: boolean;
  latency_ms: number;
  consecutive_errors: number;
  total_failures: number;
  last_checked?: string;
  last_error?: string;
  cooldown_until?: string;
  cooldown_remaining_sec?: number;
  bound_accounts: number;
  bound_by_provider?: Record<string, number>;
}

export interface KamiWorkerStats {
  running: boolean;
  running_account_id?: string;
  running_email?: string;
  running_phase?: string;
  running_phase_label?: string;
  running_started_at?: string;
  queue_length: number;
  queued_account_ids?: string[];
  total_succeeded: number;
  total_failed: number;
  last_run_at?: string;
  last_error?: string;
}

export interface KamiLoginTaskResult {
  account_id: string;
  email: string;
  ok: boolean;
  cancelled?: boolean;
  error?: string;
}

export interface KamiLoginTask {
  id: string;
  status: "queued" | "running" | "completed" | "failed" | string;
  total: number;
  completed: number;
  success: number;
  failed: number;
  cancelled?: number;
  current_account_id?: string;
  current_email?: string;
  current_phase?: string;
  current_phase_label?: string;
  current_started_at?: string;
  queued_account_ids?: string[];
  dismissed?: boolean;
  results: KamiLoginTaskResult[];
  created_at: string;
  updated_at: string;
}

export interface ProbeTask {
  id: string;
  status: "running" | "completed" | string;
  total: number;
  probed: number;
  passed: number;
  failed: number;
  dismissed?: boolean;
  results?: Array<{
    id?: string;
    email?: string;
    ok?: boolean;
    latency_ms?: number;
    error?: string;
  }>;
  created_at: string;
  updated_at: string;
}

export interface BulkActionTaskItemResult {
  id: string;
  email?: string;
  ok: boolean;
  error?: string;
  message?: string;
}

export interface BulkActionTask {
  id: string;
  provider: string;
  action: string;
  action_label?: string;
  status: "running" | "completed" | "cancelled" | string;
  total: number;
  completed: number;
  success: number;
  failed: number;
  cancelled?: number;
  current_account_id?: string;
  current_email?: string;
  current_phase_label?: string;
  current_started_at?: string;
  queued_account_ids?: string[];
  results: BulkActionTaskItemResult[];
  created_at: string;
  updated_at: string;
  dismissed?: boolean;
}

export interface AuditSummary {
  capacity: number;
  buffered_count: number;
  total_requests: number;
  failed_requests: number;
  failover_recovered: number;
  total_events: number;
  file_logging: boolean;
  log_file?: string;
}

export interface AuditEntry {
  id: string;
  timestamp: string;
  kind: "request" | "event" | string;
  method?: string;
  path?: string;
  model?: string;
  account_id?: string;
  account_email?: string;
  proxy?: string;
  status?: number;
  duration_ms?: number;
  failover_trace?: string;
  attempt_count?: number;
  error?: string;
  note?: string;
}

export interface ServerHealthSummary {
  status: "healthy" | "degraded" | "unhealthy" | string;
  services_total: number;
  services_running: number;
  services_disabled: number;
  services_stopped: number;
  subsystems_total: number;
  subsystems_healthy: number;
  subsystems_degraded: number;
  goroutines: number;
  mem_alloc_mb: number;
}

export interface BackgroundServiceStatus {
  name: string;
  label: string;
  category: "worker" | "scheduler" | string;
  enabled: boolean;
  running: boolean;
  status: "running" | "disabled" | "stopped" | string;
  interval?: string;
  started_at?: string;
  last_tick_at?: string;
  detail?: string;
}

export interface SubsystemHealth {
  name: string;
  label: string;
  status: "healthy" | "degraded" | "disabled" | "unhealthy" | string;
  detail: string;
  meta?: Record<string, unknown>;
}

export interface RuntimeMetrics {
  pid: number;
  go_version: string;
  os: string;
  arch: string;
  num_cpu: number;
  goroutines: number;
  mem_alloc_bytes: number;
  mem_alloc_mb: number;
  mem_sys_bytes: number;
  mem_sys_mb: number;
  heap_inuse_bytes: number;
  heap_objects: number;
  num_gc: number;
  last_gc_at?: string;
}

export interface ServerStatusReport {
  status: "healthy" | "degraded" | "unhealthy" | string;
  service: string;
  version: string;
  uptime_seconds: number;
  started_at: string;
  checked_at: string;
  summary: ServerHealthSummary;
  runtime: RuntimeMetrics;
  background_services: BackgroundServiceStatus[];
  subsystems: SubsystemHealth[];
}

export interface TableSyncStatus {
  table_name: string;
  last_pull_at?: string;
  initial_reconciled: boolean;
  pending_outbox: number;
  pushed_rows: number;
  pulled_rows: number;
  deleted_rows: number;
  has_blob_data?: boolean;
}

export interface DBSyncStatus {
  enabled: boolean;
  mode: "materialized" | "direct" | "local_only" | string;
  state:
    | "idle"
    | "connecting"
    | "hydrating"
    | "syncing"
    | "degraded"
    | "disabled"
    | "stopped"
    | string;
  local_path?: string;
  cloud_target?: string;
  cloud_connected: boolean;
  initial_hydrated: boolean;
  outbox_pending: number;
  last_push_at?: string;
  last_pull_at?: string;
  last_sync_latency_ms: number;
  total_pushed: number;
  total_pulled: number;
  total_deleted: number;
  consecutive_failures: number;
  last_error?: string;
  next_retry_at?: string;
  push_interval?: string;
  pull_interval?: string;
  tables?: TableSyncStatus[];
}

export interface TriggerDBSyncResponse {
  ok: boolean;
  direction: "both" | "push" | "pull" | string;
  error?: string;
  status: DBSyncStatus;
}

export interface OverviewResponse {
  service: string;
  version: string;
  uptime_seconds: number;
  started_at: string;
  auth_enabled: boolean;
  admin_auth_required?: boolean;
  external_token_enabled: boolean;
  stream_mode: boolean;
  proxies_count: number;
  proxies: string[];
  proxies_summary?: ProxySummary;
  kami_worker?: KamiWorkerStats;
  login_task?: KamiLoginTask | null;
  probe_task?: ProbeTask | null;
  bulk_task?: BulkActionTask | null;
  audit_summary?: AuditSummary;
  server_health?: ServerHealthSummary;
  providers: ProviderSummary[];
}

export interface GrokImageQuota {
  image_quota_available?: boolean;
  image_quota_remaining?: number;
  image_quota_reset_at?: string;
  image_quota_reset_estimated?: boolean;
  image_quota_checked_at?: string;
  image_quota_reason?: string;
  image_quota_probe_failed?: boolean;
  image_quota_cooldown_until?: string;
}

export interface AccountView extends GrokImageQuota {
  id: string;
  email?: string;
  account_name?: string;
  external_user_id?: string;
  profile_meta?: string;
  remark?: string;
  chatgpt_account_id?: string;
  type: string;
  status: string;
  plan_type?: string;
  token_preview?: string;
  has_refresh_token?: boolean;
  has_session_token?: boolean;
  has_kami_credentials?: boolean;
  has_totp_secret?: boolean;
  is_temporary?: boolean;
  image_limited?: boolean;
  cooldown_until?: string;
  image_cooldown_until?: string;
  renew_state?: string;
  renew_cooldown_until?: string;
  last_renew_error?: string;
  active_action?: string;
  action_phase?: string;
  action_phase_label?: string;
  action_queue_pos?: number;
  action_task_id?: string;
  action_started_at?: string;
  last_action?: string;
  last_action_ok?: boolean;
  last_action_summary?: string;
  last_action_at?: string;
  proxy?: string;
  tls_profile?: string;
  total_calls?: number;
  failed_calls?: number;
  expires_at?: string;
  remaining_days?: number;
  last_used?: string;
  last_checked?: string;
  created_at?: string;
  last_error?: string;
  capabilities?: string[];
  models?: string[];
  models_count?: number;
}

export async function fetchAuthStatus(
  overrideToken?: string
): Promise<{ auth_required: boolean; unlocked: boolean }> {
  const headers: Record<string, string> = {};
  const token = overrideToken ?? getStoredAdminToken();
  if (token) {
    headers["X-Admin-Token"] = token;
  }
  const res = await fetch("/admin/api/v1/auth/status", { headers });
  if (!res.ok) throw new Error(`Auth status failed: HTTP ${res.status}`);
  return res.json();
}

const overviewReadCache = createIdentityReadCache(4000, async (): Promise<OverviewResponse> => {
  const res = await adminFetch("/admin/api/v1/overview");
  if (!res.ok) throw new Error(`Overview failed: HTTP ${res.status}`);
  return res.json();
});

export function fetchOverview(): Promise<OverviewResponse> {
  return overviewReadCache.get();
}

const providerReadCache = createIdentityReadCache(10000, async (): Promise<ProviderDescriptor[]> => {
  const res = await adminFetch("/admin/api/v1/providers");
  if (!res.ok) throw new Error(`Providers failed: HTTP ${res.status}`);
  const data = await res.json();
  return Array.isArray(data?.providers) ? data.providers : [];
});

export function fetchProviderDescriptors(): Promise<ProviderDescriptor[]> {
  return providerReadCache.get();
}

const serverStatusReadCache = createIdentityReadCache(5000, async (): Promise<ServerStatusReport> => {
  const res = await adminFetch("/admin/api/v1/system/status");
  if (!res.ok) throw new Error(`Server status failed: HTTP ${res.status}`);
  return res.json();
});

export function fetchServerStatus(): Promise<ServerStatusReport> {
  return serverStatusReadCache.get();
}

const dbSyncStatusReadCache = createIdentityReadCache(5000, async (): Promise<DBSyncStatus> => {
  const res = await adminFetch("/admin/api/v1/db/sync/status");
  if (!res.ok) throw new Error(`DB sync status failed: HTTP ${res.status}`);
  return res.json();
});

export function fetchDBSyncStatus(): Promise<DBSyncStatus> {
  return dbSyncStatusReadCache.get();
}

export async function triggerDBSync(
  direction: "both" | "push" | "pull" = "both"
): Promise<TriggerDBSyncResponse> {
  const res = await adminFetch("/admin/api/v1/db/sync/trigger", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ direction }),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data?.error || `Trigger DB sync failed: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchAccounts(
  provider = "chatgpt",
  status = "",
  type = "",
  search = ""
): Promise<{
  provider: string;
  accounts: AccountView[];
  stats: PoolStats;
  login_task?: KamiLoginTask | null;
  probe_task?: ProbeTask | null;
  bulk_task?: BulkActionTask | null;
  kami_worker?: KamiWorkerStats;
}> {
  const params = new URLSearchParams();
  if (status) params.set("status", status);
  if (type) params.set("type", type);
  if (search) params.set("q", search);
  const qs = params.toString();
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts${qs ? `?${qs}` : ""}`
  );
  if (!res.ok) throw new Error(`Fetch accounts failed: HTTP ${res.status}`);
  return res.json();
}

export async function bulkUpdateAccountProxy(
  provider: string,
  accountIds: string[],
  proxyUrl: string,
  options?: {
    mode?: "fixed" | "distribute" | "random_multiport";
    regions?: string[];
    proxyUrls?: string[];
  }
): Promise<{
  provider: string;
  mode?: string;
  result: {
    total: number;
    updated: number;
    failed: number;
    unique_proxies_used?: number;
    results: {
      id: string;
      email: string;
      proxy_url?: string;
      node_name?: string;
      region?: string;
      ok: boolean;
      error?: string;
    }[];
  };
}> {
  const payload: Record<string, unknown> = {
    account_ids: accountIds,
    proxy_url: proxyUrl,
  };
  if (options?.mode) payload.mode = options.mode;
  if (options?.regions?.length) payload.regions = options.regions;
  if (options?.proxyUrls?.length) payload.proxy_urls = options.proxyUrls;
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/bulk-proxy`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Bulk proxy update failed: HTTP ${res.status}`);
  }
  return data;
}

export async function bulkAccountAction(
  provider: string,
  accountIds: string[],
  action: AccountActionType,
  options?: { headless?: boolean; async?: boolean }
): Promise<{
  provider: string;
  action: string;
  task?: BulkActionTask;
  result?: {
    total: number;
    success: number;
    failed: number;
    results: { id: string; ok: boolean; error?: string; message?: string }[];
  };
  stats?: PoolStats;
}> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/bulk-action`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        account_ids: accountIds,
        action,
        headless: options?.headless,
        async: options?.async,
      }),
    }
  );
  if (!res.ok) {
    let errMessage = `HTTP ${res.status}`;
    try {
      const data = await res.json();
      errMessage = data?.error?.message || errMessage;
    } catch {
      const text = await res.text().catch(() => "");
      if (text) {
        errMessage = text.length > 120 ? text.slice(0, 120) + "..." : text;
      }
    }
    const err = new Error(errMessage) as any;
    err.status = res.status;
    throw err;
  }
  return res.json();
}

export async function cancelBulkActionTask(
  provider = "chatgpt",
  taskId?: string
): Promise<{ ok: boolean }> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/bulk-action/cancel`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ task_id: taskId }),
    }
  );
  if (!res.ok) throw new Error(`Cancel bulk task failed: HTTP ${res.status}`);
  return res.json();
}

export interface BannedDataPurgeResult {
  provider: string;
  removed_memory: number;
  pool_records_deleted: number;
  restrictions_deleted: number;
  profile_proxies_deleted: number;
  runtime_states_deleted: number;
  file_entries_removed: number;
}

export async function cleanBannedAccounts(
  provider: string,
  options?: { confirm?: boolean; clearRestrictions?: boolean }
): Promise<{
  ok: boolean;
  provider: string;
  result: BannedDataPurgeResult;
  summary: string;
  stats: PoolStats;
}> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/clean-banned`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        confirm: options?.confirm ?? true,
        clear_restrictions: options?.clearRestrictions ?? true,
      }),
    }
  );
  if (!res.ok) {
    let errMessage = `HTTP ${res.status}`;
    try {
      const data = await res.json();
      errMessage = data?.error?.message || errMessage;
    } catch {
      const text = await res.text().catch(() => "");
      if (text) {
        errMessage = text.length > 120 ? text.slice(0, 120) + "..." : text;
      }
    }
    throw new Error(errMessage);
  }
  return res.json();
}

export type AccountActionType =
  | "probe"
  | "refresh_quota"
  | "refresh"
  | "enable"
  | "disable"
  | "standby"
  | "activate"
  | "delete"
  | "totp"
  | "sync_chrome"
  | "extract_chrome"
  | "browser_login"
  | "launch_debug_chrome"
  | "get_cookie"
  | "get_auth_info"
  | "update_cookie"
  | "update_password"
  | "update_remark"
  | "sync_profile"
  | "open_web"
  | "open_flow"
  | "login";

export interface LocalChromeProfile {
  browser: string;
  browser_label: string;
  user_data_dir: string;
  profile_dir: string;
  display_name: string;
  email?: string;
  gaia_name?: string;
  is_active?: boolean;
}

export interface GeminiProfileMeta {
  source?: string;
  tier?: string;
  flow_access?: boolean;
  flow_credits?: number;
  profile_dir?: string;
  profile_dir_exists?: boolean;
  tls_profile?: string;
  sticky_proxy?: string;
  psidts_rotated_at?: string;
  synced_at?: string;
  has_1psid?: boolean;
  has_1psidts?: boolean;
  has_1psidcc?: boolean;
  has_sid?: boolean;
  has_sapisid?: boolean;
  has_labs_session?: boolean;
  snlm0e_ready?: boolean;
  snlm0e_synced_at?: string;
  bl_present?: boolean;
  fsid_present?: boolean;
}

export function parseGeminiProfileMeta(raw?: string): GeminiProfileMeta | null {
  if (!raw) return null;
  try {
    const parsed = JSON.parse(raw);
    if (parsed && typeof parsed === "object") {
      return parsed as GeminiProfileMeta;
    }
  } catch {
    // ignore malformed json
  }
  return null;
}

export async function executeAccountAction(
  provider: string,
  accountId: string,
  action: AccountActionType,
  options?: {
    headless?: boolean;
    useProxy?: boolean;
    skipProxy?: boolean;
    userDataDir?: string;
    cookie?: string;
    password?: string;
    remark?: string;
  }
): Promise<{
  provider: string;
  stats: PoolStats;
  result: {
    id?: string;
    target_id?: string;
    ok?: boolean;
    updated?: boolean;
    available?: boolean;
    status?: string;
    tier?: string;
    flow_access?: boolean;
    latency_ms?: number;
    models_count?: number;
    models?: string[];
    error?: string;
    message?: string;
    email?: string;
    account_name?: string;
    external_user_id?: string;
    profile_meta?: string;
    remark?: string;
    last_checked?: string;
    totp_code?: string;
    remaining_seconds?: number;
    expires_at?: string;
    deleted?: boolean;
    queued?: boolean;
    task_id?: string;
    task?: KamiLoginTask;
    cookie?: string;
    cookie_editor_json?: string;
    token_preview?: string;
    profile_dir?: string;
    tls_profile?: string;
    proxy?: string;
    plan_type?: string;
    flow_credits?: number;
    created?: boolean;
    launch_command?: string;
    launch_command_powershell?: string;
    hint?: string;
    count?: number;
    url?: string;
    proxy_bound?: boolean;
  };
}> {
  const payload: Record<string, unknown> = { action };
  if (typeof options?.headless === "boolean") {
    payload.headless = options.headless;
  }
  if (typeof options?.useProxy === "boolean") {
    payload.use_proxy = options.useProxy;
  }
  if (typeof options?.skipProxy === "boolean") {
    payload.skip_proxy = options.skipProxy;
  }
  if (typeof options?.userDataDir === "string" && options.userDataDir.trim()) {
    payload.user_data_dir = options.userDataDir.trim();
  }
  if (typeof options?.cookie === "string") {
    payload.cookie = options.cookie;
  }
  if (typeof options?.password === "string") {
    payload.password = options.password;
  }
  if (typeof options?.remark === "string") {
    payload.remark = options.remark;
  }
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/${encodeURIComponent(accountId)}/action`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Action failed: HTTP ${res.status}`);
  }
  return data;
}

export interface ModelPermission {
  model: string;
  name: string;
  inference: boolean;
  fine_tune: boolean;
  deploy: boolean;
}

export interface ModelPermissionPage {
  workspace_id: string;
  scope: "AUTHORIZED" | "AUTHORIZABLE";
  total: number;
  page_no: number;
  page_size: number;
  permissions: ModelPermission[];
}

export async function fetchAccountModelPermissions(
  provider: string,
  accountId: string,
  scope: "AUTHORIZED" | "AUTHORIZABLE",
  name = ""
): Promise<ModelPermissionPage> {
  const qs = new URLSearchParams({ scope, page_size: "200" });
  if (name.trim()) qs.set("name", name.trim());
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/${encodeURIComponent(accountId)}/model-permissions?${qs}`
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `查询模型权限失败: HTTP ${res.status}`);
  }
  return data.result as ModelPermissionPage;
}

export async function updateAccountModelPermissions(
  provider: string,
  accountId: string,
  models: { model: string; inference: boolean }[]
): Promise<{ ok: boolean; updated: number; message: string }> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/${encodeURIComponent(accountId)}/model-permissions`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ models }),
    }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `更新模型权限失败: HTTP ${res.status}`);
  }
  return data.result as { ok: boolean; updated: number; message: string };
}

export async function updateAccountRemark(
  provider: string,
  accountId: string,
  remark: string
) {
  return executeAccountAction(provider, accountId, "update_remark", { remark });
}

export async function probeAllAccounts(
  provider = "chatgpt",
  asyncMode = true
): Promise<{
  provider: string;
  task?: ProbeTask;
  probed: number;
  passed: number;
  failed: number;
  stats: PoolStats;
}> {
  const qs = asyncMode ? "?async=true" : "";
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/pool/probe-all${qs}`,
    { method: "POST" }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Probe failed: HTTP ${res.status}`);
  }
  return data;
}

export async function cancelKamiLogin(
  provider = "chatgpt",
  payload: {
    task_id?: string;
    account_id?: string;
    account_ids?: string[];
    cancel_all?: boolean;
    queue?: "login" | "renew" | "all";
  }
): Promise<{
  provider: string;
  cancelled: number;
  task?: KamiLoginTask | null;
  stats: PoolStats;
}> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/kami-login/cancel`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Cancel failed: HTTP ${res.status}`);
  }
  return data;
}

export async function dismissAdminTask(
  provider = "chatgpt",
  payload: { kind?: "login" | "probe" | "bulk"; task_id?: string }
): Promise<{ ok: boolean; dismissed: boolean }> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/tasks/dismiss`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Dismiss failed: HTTP ${res.status}`);
  }
  return data;
}

export interface AccountLoginHelperResponse {
  provider: string;
  id: string;
  email: string;
  password?: string;
  has_password?: boolean;
  has_totp?: boolean;
  totp_code?: string;
  totp_remaining_seconds?: number;
  totp_error?: string;
  proxy?: string;
}

export async function fetchAccountLoginHelper(
  provider: string,
  accountId: string
): Promise<AccountLoginHelperResponse> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/${encodeURIComponent(accountId)}/login-helper`
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Fetch login helper failed: HTTP ${res.status}`);
  }
  return data;
}

export async function loginKamiAccounts(
  provider = "chatgpt",
  headless = false,
  force = false,
  accountIds: string[] = [],
  options?: { useProxy?: boolean; skipProxy?: boolean; userDataDir?: string }
): Promise<{
  provider: string;
  task: KamiLoginTask;
}> {
  const payload: Record<string, unknown> = {
    headless,
    force,
    account_ids: accountIds,
  };
  if (typeof options?.useProxy === "boolean") {
    payload.use_proxy = options.useProxy;
  }
  if (typeof options?.skipProxy === "boolean") {
    payload.skip_proxy = options.skipProxy;
  }
  if (typeof options?.userDataDir === "string" && options.userDataDir.trim()) {
    payload.user_data_dir = options.userDataDir.trim();
  }
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/kami-login`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Kami login failed: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchKamiLoginTask(
  provider: string,
  taskId: string
): Promise<{ provider: string; task: KamiLoginTask }> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/kami-login/tasks/${encodeURIComponent(taskId)}`
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Fetch login task failed: HTTP ${res.status}`);
  }
  return data;
}

export async function importAccounts(params: {
  provider: string;
  credentialType: string;
  rawText: string;
  persist?: boolean;
  autoLogin?: boolean;
  headless?: boolean;
  generateCount?: number;
  targetId?: string;
  accountName?: string;
  externalUserId?: string;
  profileMeta?: string;
  remark?: string;
}): Promise<{
  provider: string;
  stats: PoolStats;
  result: {
    added: number;
    skipped: number;
    failed: number;
    total_pool: number;
    persisted: boolean;
    messages?: string[];
    login_task?: KamiLoginTask;
  };
}> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(params.provider)}/accounts/import`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        credential_type: params.credentialType,
        raw_text: params.rawText,
        persist: params.persist ?? true,
        auto_login: params.autoLogin ?? false,
        headless: params.headless ?? false,
        generate_count: params.generateCount ?? 0,
        ...(params.targetId ? { target_id: params.targetId } : {}),
        ...(params.accountName ? { account_name: params.accountName } : {}),
        ...(params.externalUserId ? { external_user_id: params.externalUserId } : {}),
        ...(params.profileMeta ? { profile_meta: params.profileMeta } : {}),
        ...(params.remark ? { remark: params.remark } : {}),
      }),
    }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Import failed: HTTP ${res.status}`);
  }
  return data;
}

export type ExportPoolFormat =
  | "sub2api_json"
  | "access_tokens"
  | "kami"
  | "gemini_json"
  | "cookie_editor_json"
  | "cookie_txt";

export async function exportAccounts(params: {
  provider?: string;
  format: ExportPoolFormat;
  includeSecrets?: boolean;
  download?: boolean;
}): Promise<{
  filename: string;
  content: string;
  contentType: string;
  redacted: boolean;
}> {
  const provider = params.provider || "chatgpt";
  const qs = new URLSearchParams({
    format: params.format,
    include_secrets: params.includeSecrets ? "true" : "false",
    download: params.download ? "true" : "false",
  });
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/export?${qs.toString()}`
  );
  if (!res.ok) {
    const errText = await res.text();
    throw new Error(errText || `Export failed: HTTP ${res.status}`);
  }
  const contentType = res.headers.get("content-type") || "text/plain";
  const redacted = res.headers.get("X-Secrets-Redacted") === "true";
  const raw = await res.text();
  const content = contentType.includes("application/json")
    ? JSON.stringify(JSON.parse(raw), null, 2)
    : raw;
  const filenameMap: Record<ExportPoolFormat, string> = {
    sub2api_json: "ai_web_free_sub2api.json",
    access_tokens: "access_tokens.txt",
    kami: "kami_accounts.txt",
    gemini_json: "gemini_pool_accounts.json",
    cookie_editor_json: "gemini_cookie_editor.json",
    cookie_txt: "gemini_cookies.txt",
  };
  const filename = filenameMap[params.format] || "pool_export.txt";
  return { filename, content, contentType, redacted };
}

export interface LocalChromeProfilesResponse {
  provider: string;
  profiles: LocalChromeProfile[];
  launch_command: string;
  launch_command_powershell?: string;
}

export async function fetchChromeProfiles(
  provider = "gemini"
): Promise<LocalChromeProfilesResponse> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/chrome-profiles`
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Fetch Chrome profiles failed: HTTP ${res.status}`);
  }
  return data;
}

export async function launchDebugChrome(
  provider = "gemini",
  payload?: {
    browser?: string;
    port?: number;
    target_url?: string;
    user_data_dir?: string;
    proxy?: string;
    target_id?: string;
  }
): Promise<{
  provider: string;
  result: {
    ok?: boolean;
    debug_url?: string;
    port?: number;
    user_data_dir?: string;
    already_running?: boolean;
    message?: string;
    error?: string;
    launch_command?: string;
    launch_command_powershell?: string;
    hint?: string;
  };
}> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/launch-debug-chrome`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload || {}),
    }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Launch debug Chrome failed: HTTP ${res.status}`);
  }
  return data;
}

export async function extractFromChromeCDP(
  provider = "gemini",
  payload: {
    debug_url?: string;
    browser?: string;
    user_data_dir?: string;
    profile_dir?: string;
    target_id?: string;
    account_id?: string;
    email?: string;
    remark?: string;
  }
): Promise<{
  provider: string;
  stats: PoolStats;
  result: {
    ok?: boolean;
    id?: string;
    target_id?: string;
    account_id?: string;
    created?: boolean;
    email?: string;
    account_name?: string;
    plan_type?: string;
    tier?: string;
    flow_access?: boolean;
    proxy?: string;
    tls_profile?: string;
    profile_dir?: string;
    profile_meta?: string;
    token_preview?: string;
    count?: number;
    message?: string;
    error?: string;
    launch_command?: string;
    launch_command_powershell?: string;
    hint?: string;
  };
}> {
  const endpoint =
    provider === "grok"
      ? `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/extract-chrome`
      : `/admin/api/v1/providers/${encodeURIComponent(provider)}/extract-cdp`;
  const res = await adminFetch(endpoint, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Chrome CDP extract failed: HTTP ${res.status}`);
  }
  return data;
}

// ---- 人工在环引导式注册（Grok 有头注册 demo）----

export interface GuidedSignupPhaseEvent {
  phase: string;
  label: string;
  at: string;
}

export interface GuidedSignupProbe {
  ok: boolean;
  status: string;
  http_status?: number;
  latency_ms: number;
  message: string;
}

export type GuidedSignupStatus =
  | "running"
  | "cancelling"
  | "completed"
  | "failed"
  | "cancelled"
  | string;

/** 引导式注册任务的脱敏快照：不含密码与 Cookie。 */
export interface GuidedSignupTask {
  id: string;
  provider: string;
  email: string;
  status: GuidedSignupStatus;
  phase: string;
  phase_label: string;
  email_prefilled: boolean;
  browser_closed: boolean;
  profile_dir?: string;
  proxy_mode: string;
  error?: string;
  account_id?: string;
  account_status?: string;
  probe?: GuidedSignupProbe;
  phases: GuidedSignupPhaseEvent[];
  timeout_seconds: number;
  created_at: string;
  updated_at: string;
  expires_at?: string;
  finished_at?: string;
}

/** 同一渠道已有注册任务在进行：携带该任务，界面可直接接续进度。 */
export class GuidedSignupBusyError extends Error {
  readonly task: GuidedSignupTask | null;

  constructor(message: string, task: GuidedSignupTask | null = null) {
    super(message);
    this.name = "GuidedSignupBusyError";
    this.task = task;
  }
}

export async function startGuidedSignup(
  provider = "grok",
  payload: { email: string; password: string; useProxy?: boolean }
): Promise<{ provider: string; task: GuidedSignupTask }> {
  const body: Record<string, unknown> = { email: payload.email, password: payload.password };
  if (typeof payload.useProxy === "boolean") {
    body.use_proxy = payload.useProxy;
  }
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/signup`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    }
  );
  const data = await res.json();
  if (!res.ok) {
    const message = data?.error?.message || `Start signup failed: HTTP ${res.status}`;
    if (res.status === 409) {
      throw new GuidedSignupBusyError(message, data?.task ?? null);
    }
    throw new Error(message);
  }
  return data;
}

export async function fetchGuidedSignupTask(
  provider = "grok",
  taskId: string
): Promise<{ provider: string; task: GuidedSignupTask }> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/signup/tasks/${encodeURIComponent(taskId)}`
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Fetch signup task failed: HTTP ${res.status}`);
  }
  return data;
}

export async function cancelGuidedSignup(
  provider = "grok",
  taskId: string
): Promise<{ provider: string; task: GuidedSignupTask }> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/signup/cancel`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ task_id: taskId }),
    }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Cancel signup failed: HTTP ${res.status}`);
  }
  return data;
}

export interface ProxiesResponse {
  active_profile?: string;
  env_profile?: string;
  view_profile?: string;
  multiport_enabled?: boolean;
  multiport_node_count?: number;
  multiport_source_profile?: string;
  other_profile_multiport_count?: number;
  single_node_protected?: boolean;
  breaker_policy?: ProxyBreakerPolicy;
  global_fallback_proxy?: string;
  profiles?: ProxyProfileSummary[];
  clash_config?: ClashConfigSummary;
  summary: ProxySummary;
  nodes: ProxyNodeStatus[];
}

const defaultProxiesReadCache = createIdentityReadCache(4000, async (): Promise<ProxiesResponse> => {
  const res = await adminFetch("/admin/api/v1/proxies");
  if (!res.ok) throw new Error(`Fetch proxies failed: HTTP ${res.status}`);
  return res.json();
});

export async function fetchProxies(
  profile?: string,
  options?: { includeAll?: boolean }
): Promise<ProxiesResponse> {
  if (!profile && !options?.includeAll) {
    return defaultProxiesReadCache.get();
  }
  const qs = new URLSearchParams();
  if (profile) qs.set("profile", profile);
  if (options?.includeAll) qs.set("include_all", "true");
  const suffix = qs.toString() ? `?${qs.toString()}` : "";
  const res = await adminFetch(`/admin/api/v1/proxies${suffix}`);
  if (!res.ok) throw new Error(`Fetch proxies failed: HTTP ${res.status}`);
  return res.json();
}

export async function probeProxies(options?: {
  profile?: string;
  source?: "all" | "manual" | "clash_sub";
  nodeIds?: string[];
}): Promise<{
  profile?: string;
  source?: string;
  probed?: number;
  migrated?: number;
  migration_skipped?: number;
  migration_skipped_reason?: string;
  summary: ProxySummary;
  nodes: ProxyNodeStatus[];
}> {
  const hasOptions = Boolean(
    options &&
      (options.profile ||
        (options.source && options.source !== "all") ||
        (options.nodeIds && options.nodeIds.length > 0))
  );
  const init: RequestInit = { method: "POST" };
  if (hasOptions && options) {
    init.headers = { "Content-Type": "application/json" };
    init.body = JSON.stringify({
      ...(options.profile ? { profile: options.profile } : {}),
      ...(options.source && options.source !== "all" ? { source: options.source } : {}),
      ...(options.nodeIds && options.nodeIds.length > 0 ? { node_ids: options.nodeIds } : {}),
    });
  }
  const res = await adminFetch("/admin/api/v1/proxies/probe", init);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Probe proxies failed: HTTP ${res.status}`);
  }
  return data;
}

export async function resetAllCoolingProxies(): Promise<{
  recovered: number;
  summary: ProxySummary;
  nodes: ProxyNodeStatus[];
}> {
  const res = await adminFetch("/admin/api/v1/proxies/reset-cooling", {
    method: "POST",
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Reset cooling proxies failed: HTTP ${res.status}`);
  }
  return data;
}

export async function createProxyNode(params: {
  profile?: string;
  url: string;
  node_name?: string;
  region?: string;
  remark?: string;
  enabled?: boolean;
  probe_now?: boolean;
}): Promise<{
  node: ProxyNodeStatus;
  probe?: ProxyProbeDetail | null;
  probe_error?: string;
  profiles?: ProxyProfileSummary[];
}> {
  const res = await adminFetch("/admin/api/v1/proxies/nodes", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(params),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Create proxy node failed: HTTP ${res.status}`);
  }
  return data;
}

export async function updateProxyNode(
  id: string,
  params: {
    url?: string;
    node_name?: string;
    region?: string;
    remark?: string;
    enabled?: boolean;
    migrate_bound?: boolean;
    probe_now?: boolean;
  }
): Promise<{
  node: ProxyNodeStatus;
  migrated: number;
  bound_accounts: number;
  probe?: ProxyProbeDetail | null;
  probe_error?: string;
  profiles?: ProxyProfileSummary[];
}> {
  const res = await adminFetch(`/admin/api/v1/proxies/nodes/${encodeURIComponent(id)}`, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(params),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Update proxy node failed: HTTP ${res.status}`);
  }
  return data;
}

export async function deleteProxyNode(
  id: string,
  migrateOnDelete = true
): Promise<{
  deleted: ProxyNodeStatus;
  migrated: number;
  profiles?: ProxyProfileSummary[];
}> {
  const res = await adminFetch(
    `/admin/api/v1/proxies/nodes/${encodeURIComponent(id)}?migrate_on_delete=${migrateOnDelete ? "true" : "false"}`,
    { method: "DELETE" }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Delete proxy node failed: HTTP ${res.status}`);
  }
  return data;
}

export async function probeSingleProxyNode(
  id: string,
  tripOnFailure = false
): Promise<{
  ok: boolean;
  url: string;
  profile: string;
  detail: ProxyProbeDetail;
  error?: string;
  node?: ProxyNodeStatus | null;
}> {
  const res = await adminFetch(`/admin/api/v1/proxies/nodes/${encodeURIComponent(id)}/probe`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ trip_on_failure: tripOnFailure }),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Probe node failed: HTTP ${res.status}`);
  }
  return data;
}

export async function resetSingleProxyNode(
  id: string,
  probeFirst = false
): Promise<{
  ok: boolean;
  reset: boolean;
  url: string;
  node?: ProxyNodeStatus | null;
  probe?: ProxyProbeDetail | null;
  probe_error?: string;
}> {
  const res = await adminFetch(`/admin/api/v1/proxies/nodes/${encodeURIComponent(id)}/reset`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ probe_first: probeFirst }),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Reset proxy node failed: HTTP ${res.status}`);
  }
  return data;
}

async function mihomoRequest<T>(route: string, action: string, init?: RequestInit): Promise<T> {
  const res = await adminFetch(`/admin/api/v1/proxies/mihomo/${route}`, init);
  const data = await res.json().catch(() => null);
  if (!res.ok || data == null) {
    const reason = data?.error?.message || data?.launch?.message || (res.ok ? "响应不是有效 JSON" : "");
    throw new Error(`${action}：失败（HTTP ${res.status}）${reason ? `：${reason}` : ""}`);
  }
  return data;
}

export function fetchMihomoStatus(signal?: AbortSignal): Promise<{ mihomo: MihomoStatus; launch?: MihomoLaunchStatus }> {
  return mihomoRequest("status", "检测 Mihomo 状态", { signal, cache: "no-store" });
}

export function startMihomo(id: string, signal?: AbortSignal): Promise<{ launch: MihomoLaunchStatus }> {
  return mihomoRequest("start", "启动 Mihomo", {
    method: "POST", signal, headers: { "Content-Type": "application/json" }, body: JSON.stringify({ id }),
  });
}

export function selectMihomoDeployment(id: string): Promise<{ ok: boolean }> {
  return mihomoRequest("selection", "保存 Mihomo 部署", {
    method: "PUT", signal: AbortSignal.timeout(8_000), headers: { "Content-Type": "application/json" }, body: JSON.stringify({ id }),
  });
}

export function saveMihomoExecutablePath(path: string): Promise<{ ok: boolean; launch?: MihomoLaunchStatus }> {
  return mihomoRequest("selection", "保存 Mihomo 可执行文件路径", {
    method: "PUT", signal: AbortSignal.timeout(8_000), headers: { "Content-Type": "application/json" }, body: JSON.stringify({ path }),
  });
}

export async function toggleMultiportProxies(params: {
  profile?: string;
  enabled: boolean;
  migrate_strategy?: "fallback_manual" | "keep_warning";
  force?: boolean;
}): Promise<{
  profile: string;
  multiport_enabled: boolean;
  affected_count: number;
  affected_accounts?: BoundAccountBrief[];
  migrated: number;
  restored: number;
  mihomo_status?: MihomoStatus | null;
  remaining_pool_cnt: number;
}> {
  const res = await adminFetch("/admin/api/v1/proxies/multiport/toggle", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(params),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Toggle multiport failed: HTTP ${res.status}`);
  }
  return data;
}

export async function createCustomProxyProfile(profile: string): Promise<{
  profile: string;
  profiles: ProxyProfileSummary[];
}> {
  const res = await adminFetch("/admin/api/v1/proxies/profiles", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ profile }),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Create profile failed: HTTP ${res.status}`);
  }
  return data;
}

export async function deleteCustomProxyProfile(profile: string): Promise<{
  deleted: string;
  profiles: ProxyProfileSummary[];
}> {
  const res = await adminFetch(`/admin/api/v1/proxies/profiles/${encodeURIComponent(profile)}`, {
    method: "DELETE",
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Delete profile failed: HTTP ${res.status}`);
  }
  return data;
}

export async function updateProxies(
  proxies: string[],
  persist = true,
  profile?: string,
  mode: "replace" | "append" = "replace"
): Promise<{
  profile?: string;
  active_profile?: string;
  proxies_count: number;
  proxies: string[];
  migrated: number;
  profiles?: ProxyProfileSummary[];
}> {
  const res = await adminFetch("/admin/api/v1/proxies", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ proxies, persist, profile, mode }),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Update proxies failed: HTTP ${res.status}`);
  }
  return data;
}

export async function switchProxyProfile(profile: string): Promise<{
  active_profile: string;
  env_profile: string;
  multiport_enabled?: boolean;
  migrated: number;
  summary: ProxySummary;
  nodes: ProxyNodeStatus[];
  profiles: ProxyProfileSummary[];
}> {
  const res = await adminFetch("/admin/api/v1/proxies/profile", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ profile }),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Switch profile failed: HTTP ${res.status}`);
  }
  return data;
}

export async function syncClashProxies(params: {
  sub_url?: string;
  raw_subscription?: string;
  target_profile?: string;
  listen_host?: string;
  start_port?: number;
  max_ports?: number;
  exclude_regex?: string;
  priority_regions?: string;
  config_path?: string;
  mihomo_api_url?: string;
  mihomo_api_secret?: string;
  sync_interval_hours?: number;
  write_config?: boolean;
  reload_mihomo?: boolean;
  activate_profile?: boolean;
  enable_multiport?: boolean;
  save_settings?: boolean;
}): Promise<{
  result: ClashSyncResult;
  active_profile: string;
  multiport_enabled?: boolean;
  migrated: number;
  profiles: ProxyProfileSummary[];
}> {
  const res = await adminFetch("/admin/api/v1/proxies/clash-sync", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(params),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Clash sync failed: HTTP ${res.status}`);
  }
  return data;
}

const defaultLogsReadCache = createIdentityReadCache(4000, async () => {
  const res = await adminFetch("/admin/api/v1/logs?filter=all&limit=60");
  if (!res.ok) throw new Error(`Fetch logs failed: HTTP ${res.status}`);
  return res.json();
});

export async function fetchLogs(params?: {
  filter?: string;
  path?: string;
  limit?: number;
}): Promise<{
  summary: AuditSummary;
  entries: AuditEntry[];
}> {
  if (params?.filter === "all" && !params?.path && params?.limit === 60) {
    return defaultLogsReadCache.get();
  }
  const qs = new URLSearchParams();
  if (params?.filter) qs.set("filter", params.filter);
  if (params?.path) qs.set("path", params.path);
  if (params?.limit) qs.set("limit", String(params.limit));
  const query = qs.toString();
  const res = await adminFetch(`/admin/api/v1/logs${query ? `?${query}` : ""}`);
  if (!res.ok) throw new Error(`Fetch logs failed: HTTP ${res.status}`);
  return res.json();
}

export interface ModelsCatalogItem {
  id: string;
  owned_by?: string;
  source?: "upstream" | "builtin" | string;
}

export interface ModelsCatalogResult {
  data: ModelsCatalogItem[];
  source: "live" | "cache" | "fallback";
  cached_at?: string;
  upstream_count?: number;
  warning?: string;
}

async function parseGatewayApiError(
  res: Response,
  hasCustomApiKey = false
): Promise<string> {
  let errMsg = `HTTP ${res.status}`;
  try {
    const errBody = await res.json();
    errMsg =
      errBody?.error?.message ||
      (typeof errBody?.error === "string" ? errBody.error : errMsg);
  } catch {
    // ignore non-json error body
  }
  if (
    res.status === 401 &&
    hasCustomApiKey &&
    (errMsg === "Unauthorized" || errMsg === "invalid API key")
  ) {
    return `网关鉴权失败 (${errMsg})：请检查自定义网关 API Key 是否正确，或留空以走管理台直连`;
  }
  return errMsg;
}

export async function fetchAdminModelsCatalog(options?: {
  refresh?: boolean;
  apiKey?: string;
}): Promise<ModelsCatalogResult> {
  const apiKey = options?.apiKey?.trim();
  const useCacheParam = options?.refresh ? "" : "?use_cache=true";
  if (apiKey) {
    const res = await fetch(`/v1/models${useCacheParam}`, {
      headers: { Authorization: `Bearer ${apiKey}` },
    });
    if (!res.ok) {
      throw new Error(await parseGatewayApiError(res, true));
    }
    const data = await res.json();
    return {
      data: Array.isArray(data?.data) ? data.data : [],
      source: "live",
      cached_at: new Date().toISOString(),
    };
  }

  const refreshParam = options?.refresh ? "?refresh=true" : "";
  try {
    const res = await adminFetch(
      `/admin/api/v1/models${refreshParam}`
    );
    if (res.ok) {
      const data = await res.json();
      return {
        data: Array.isArray(data?.data) ? data.data : [],
        source: data?.source || "live",
        cached_at: data?.cached_at,
        upstream_count: data?.upstream_count,
        warning: data?.warning,
      };
    }
  } catch (err) {
    if (err instanceof AdminUnauthorizedError) {
      throw err;
    }
  }

  const res = await fetch(`/v1/models${useCacheParam}`);
  if (!res.ok) {
    throw new Error(await parseGatewayApiError(res, false));
  }
  const data = await res.json();
  return {
    data: Array.isArray(data?.data) ? data.data : [],
    source: "live",
    cached_at: new Date().toISOString(),
  };
}

export async function fetchModelsCatalog(
  apiKey?: string
): Promise<ModelsCatalogItem[]> {
  const res = await fetchAdminModelsCatalog({ apiKey });
  return res.data;
}

async function postImageEndpoint<T>(
  adminPath: string,
  gatewayPath: string,
  init: RequestInit,
  apiKey?: string
): Promise<T> {
  const customKey = apiKey?.trim();
  let res: Response;
  if (customKey) {
    const headers = new Headers(init.headers);
    headers.set("Authorization", `Bearer ${customKey}`);
    res = await fetch(gatewayPath, { ...init, headers });
  } else {
    res = await adminFetch(adminPath, init);
  }
  if (!res.ok) {
    throw new Error(await parseGatewayApiError(res, Boolean(customKey)));
  }
  return res.json();
}

export async function generateImage(params: {
  prompt: string;
  model: string;
  size: string;
  quality: string;
  n?: number;
  apiKey?: string;
}): Promise<{ data: Array<{ url?: string; b64_json?: string; revised_prompt?: string }> }> {
  return postImageEndpoint(
    "/admin/api/v1/images/generations",
    "/v1/images/generations",
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        prompt: params.prompt,
        model: params.model,
        size: params.size,
        quality: params.quality,
        n: params.n || 1,
      }),
    },
    params.apiKey
  );
}

export async function editImageWithReferences(params: {
  prompt: string;
  model: string;
  size: string;
  files: File[];
  apiKey?: string;
}): Promise<{ data: Array<{ url?: string; b64_json?: string }> }> {
  const form = new FormData();
  form.append("prompt", params.prompt);
  form.append("model", params.model);
  form.append("size", params.size);
  params.files.forEach((f) => form.append("image", f));

  return postImageEndpoint(
    "/admin/api/v1/images/edits",
    "/v1/images/edits",
    {
      method: "POST",
      body: form,
    },
    params.apiKey
  );
}

export type OpenAIChatContentPart =
  | { type: "text"; text: string }
  | { type: "image_url"; image_url: { url: string } }
  | { type: "file"; file: { file_id: string } };

export async function uploadOpenAIFile(
  file: File,
  apiKey?: string,
  signal?: AbortSignal
): Promise<{ id: string; filename: string; bytes: number; purpose?: string }> {
  const form = new FormData();
  form.append("file", file);
  form.append("purpose", "assistants");
  const customKey = apiKey?.trim();
  const res = customKey
    ? await fetch("/v1/files", {
        method: "POST",
        headers: { Authorization: `Bearer ${customKey}` },
        body: form,
        signal,
      })
    : await adminFetch("/admin/api/v1/chat/files", {
        method: "POST",
        body: form,
        signal,
      });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data?.error?.message || data?.error || `File upload failed: HTTP ${res.status}`);
  }
  return data;
}

export class ChatCatalogError extends Error {
  readonly accessDenied: boolean;
  readonly adminUnauthorized: boolean;

  constructor(status: number, hasKey: boolean, adminUnauthorized = false) {
    // 网关可能返回内部诊断信息，界面只展示可操作的状态说明。
    const reason = status === 401
      ? (adminUnauthorized
        ? "管理端已启用 ADMIN_TOKEN 保护，请先解锁管理端或配置网关 API Key"
        : hasKey ? "网关 API Key 未通过验证，请检查或更换" : "此网关需要 API Key 才能加载模型")
      : status === 403 ? "当前授权无权访问模型目录，请检查网关权限"
      : status === 429 ? "模型目录请求过于频繁，请稍后重试"
      : "模型目录服务暂不可用，请稍后重试";
    super(`${reason}（HTTP ${status}）`);
    this.accessDenied = status === 401 || status === 403;
    this.adminUnauthorized = adminUnauthorized;
  }
}

// 未填写自定义网关 Key 时走管理台账号池直连路由；填写后沿用该网关 Key 的授权范围。
export async function fetchChatCatalog(apiKey?: string, signal?: AbortSignal): Promise<ChatCatalogItem[] | undefined> {
  const customKey = apiKey?.trim();
  let res: Response;
  if (customKey) {
    res = await fetch("/v1/models?chat_catalog=1", {
      headers: { Authorization: `Bearer ${customKey}` },
      cache: "no-store",
      signal,
    });
  } else {
    try {
      res = await adminFetch("/admin/api/v1/chat/models", {
        cache: "no-store",
        signal,
      });
    } catch (err) {
      if (err instanceof AdminUnauthorizedError) {
        throw new ChatCatalogError(401, false, true);
      }
      throw err;
    }
  }
  if (!res.ok) throw new ChatCatalogError(res.status, Boolean(customKey));
  const { data } = await res.json();
  // 旧服务器可能忽略查询参数，只返回标准模型列表。
  if (!Array.isArray(data) || data.some((item) => !item.capabilities || !item.availability)) return undefined;
  return data;
}

// 只有网关能确认尚未写流且上游允许恢复。网络异常不能作为重放依据。
export class ChatRequestError extends Error {
  readonly status: number;
  readonly code: string;
  readonly retryable: boolean;
  readonly retryAfterMs: number;

  constructor(res: Response, detail?: { code?: string; retryable?: boolean }) {
    super(`对话请求失败（HTTP ${res.status}）`);
    this.status = res.status;
    this.code = typeof detail?.code === "string" ? detail.code : "";
    this.retryable = detail?.retryable === true;
    const wait = res.headers.get("Retry-After")?.trim();
    this.retryAfterMs = !wait ? 0 : /^\d+$/.test(wait) ? Number(wait) * 1000 : Math.max(0, Date.parse(wait) - Date.now());
  }
}

export async function streamChatCompletion(params: {
  messages: Array<{ role: string; content: string | OpenAIChatContentPart[] }>;
  model: string;
  source?: ChatSource;
  mode?: "auto" | "fixed";
  singleAttempt?: boolean;
  onRequestId?: (id: string) => void;
  onModel?: (model: string) => void;
  onPromptTokens?: (tokens: number) => void;
  openuiMode: boolean;
  apiKey?: string;
  signal?: AbortSignal;
  onDelta: (deltaText: string, fullText: string) => void;
}): Promise<string> {
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
  };
  if (params.source) headers["X-Chat-Source"] = params.source;
  if (params.mode) headers["X-Chat-Mode"] = params.mode;
  if (params.mode === "auto" && params.singleAttempt) headers["X-Chat-Recovery"] = "single";
  if (params.openuiMode) {
    headers["X-OpenUI-Lang"] = "true";
  }

  const customKey = params.apiKey?.trim();
  const body = JSON.stringify({
    model: params.model,
    stream: true,
    messages: params.messages,
  });
  const res = customKey
    ? await fetch("/v1/chat/completions", {
        method: "POST",
        headers: { ...headers, Authorization: `Bearer ${customKey}` },
        signal: params.signal,
        body,
      })
    : await adminFetch("/admin/api/v1/chat/completions", {
        method: "POST",
        headers,
        signal: params.signal,
        body,
      });

  params.signal?.throwIfAborted();
  const readUsage = (tokens: unknown) => {
    if (typeof tokens === "number" && Number.isSafeInteger(tokens) && tokens > 0) params.onPromptTokens?.(tokens);
  };
  const id = res.headers.get("X-Request-ID");
  if (id) params.onRequestId?.(id);
  if (!res.ok) {
    const data = await res.json().catch(() => null);
    if (!params.mode) throw new Error(data?.error?.message || `对话请求失败（HTTP ${res.status}）`);
    throw new ChatRequestError(res, data?.error);
  }
  if (res.headers.get("content-type")?.includes("application/json")) {
    const data = await res.json();
    const text = data.choices?.[0]?.message?.content;
    params.signal?.throwIfAborted();
    if (data.error || typeof text !== "string" || !text) throw new Error("对话未返回有效内容。");
    if (typeof data.model === "string" && data.model.trim()) params.onModel?.(data.model);
    readUsage(data.usage?.prompt_tokens);
    params.onDelta(text, text);
    return text;
  }
  if (!res.body) throw new Error("对话响应为空。");
  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";
  let accumulated = "";
  let finished = false;
  const consume = (line: string) => {
    if (/^event:\s*error$/.test(line)) throw new Error("对话流返回错误。");
    if (!line.startsWith("data:")) return false;
    const payload = line.slice(5).trim();
    if (payload === "[DONE]") return true;
    if (!payload) return false;
    let parsed;
    try {
      parsed = JSON.parse(payload);
    } catch {
      throw new Error("对话响应格式异常，请检查已收到的内容。");
    }
    if (parsed.error || parsed.type === "error") throw new Error(!params.mode && parsed.error?.message || "对话流返回错误。");
    if (typeof parsed.model === "string" && parsed.model.trim()) params.onModel?.(parsed.model);
    readUsage(parsed.usage?.prompt_tokens);
    const choice = parsed.choices?.[0];
    if (choice?.finish_reason === "error") throw new Error("对话流异常结束。");
    if (choice?.finish_reason) finished = true;
    const delta = choice?.delta?.content;
    if (typeof delta === "string" && delta) {
      accumulated += delta;
      params.onDelta(delta, accumulated);
    }
    return false;
  };
  try {
    while (true) {
      const { value, done } = await reader.read();
      params.signal?.throwIfAborted();
      buffer += decoder.decode(value, { stream: !done });
      const lines = buffer.split("\n");
      buffer = done ? "" : lines.pop() || "";
      for (const line of lines) {
        if (consume(line.trim())) {
          if (!accumulated) throw new Error("对话未返回有效内容。");
          return accumulated;
        }
      }
      if (done) {
        if (finished && accumulated) return accumulated;
        throw new Error("对话流中断，请检查已收到的内容后重试。");
      }
    }
  } finally {
    void reader.cancel().catch(() => {});
    reader.releaseLock();
  }
}

export interface DiagnosticRootCauseItem {
  category: "banned" | "waf_proxy_block" | "token_expired" | "rate_limit" | "proxy_breaker" | "other" | string;
  severity: "critical" | "warning" | "info" | string;
  title: string;
  count: number;
  summary: string;
  affected_ids?: string[];
  account_emails?: string[];
  proxies?: string[];
  suggested_fixes?: string[];
}

export interface DiagnosticRepairOption {
  action: string;
  label: string;
  description: string;
  destructive: boolean;
  recommended: boolean;
  target_count: number;
}

export interface DiagnosticAccountBrief {
  id: string;
  email: string;
  type: string;
  status: string;
  reason: string;
  proxy: string;
  last_error?: string;
  renew_state?: string;
  has_refresh: boolean;
  has_session: boolean;
  has_kami: boolean;
}

export interface DiagnosticsReport {
  generated_at: string;
  health_score: number;
  overall_severity: "healthy" | "degraded" | "critical" | string;
  headline: string;
  pool_stats: PoolStats;
  proxy_summary: ProxySummary;
  kami_worker?: KamiWorkerStats;
  audit_summary: AuditSummary;
  root_causes: DiagnosticRootCauseItem[];
  flagged_accounts: DiagnosticAccountBrief[];
  tripped_proxies: ProxyNodeStatus[];
  repair_options: DiagnosticRepairOption[];
  markdown_report: string;
}

export interface DiagnosticRepairRequest {
  action:
    | "smart_heal"
    | "rebind_proxies"
    | "renew_expired"
    | "probe_all"
    | "topup_free_uuid"
    | "disable_banned"
    | "delete_banned"
    | string;
  provider?: string;
  confirm?: boolean;
  count?: number;
}

export interface DiagnosticRepairResponse {
  ok: boolean;
  action: string;
  summary: string;
  details: Record<string, number | string | boolean>;
  diagnostics: DiagnosticsReport;
}

export async function fetchDiagnostics(): Promise<DiagnosticsReport> {
  const res = await adminFetch("/admin/api/v1/diagnostics");
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `HTTP ${res.status}`);
  }
  return data;
}

export async function executeDiagnosticRepair(
  req: DiagnosticRepairRequest
): Promise<DiagnosticRepairResponse> {
  const res = await adminFetch("/admin/api/v1/diagnostics/repair", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `HTTP ${res.status}`);
  }
  return data;
}

export interface PromptVariable {
  key: string;
  label: string;
  default_value: string;
  options?: string[];
}

export interface PromptStats {
  likes: number;
  hearts: number;
  score: number;
}

export interface PromptPlazaItem {
  id: string;
  title_zh: string;
  category: string;
  prompt_en: string;
  prompt_zh: string;
  preview_url?: string;
  recommended_mode: "generations" | "edits" | string;
  recommended_model: string;
  recommended_size: string;
  variables?: PromptVariable[];
  source: "seed" | "civitai" | "lexica" | "reddit" | "huggingface" | "ai_search" | string;
  stats: PromptStats;
  updated_at: string;
}

export interface PromptSyncStatus {
  state: "idle" | "running" | "last_error" | string;
  running: boolean;
  last_synced_at?: string;
  last_error?: string;
  active_sources?: string[];
  source_counts?: Record<string, number>;
  total_count: number;
}

export interface PromptListResponse {
  items: PromptPlazaItem[];
  categories: Record<string, number>;
  sources: Record<string, number>;
  last_synced_at?: string;
  sync_status: PromptSyncStatus;
}

export interface PromptExpandRequest {
  idea: string;
  mode?: string;
  size?: string;
}

export interface PromptExpandResponse {
  title_zh: string;
  category: string;
  prompt_en: string;
  prompt_zh: string;
  recommended_mode: "generations" | "edits" | string;
  recommended_model: string;
  recommended_size: string;
  variables?: PromptVariable[];
  source: string;
}

const promptPlazaCaches = new Map<string, ReturnType<typeof createIdentityReadCache<PromptListResponse>>>();

export async function fetchPromptPlaza(params?: {
  category?: string;
  mode?: string;
  source?: string;
  q?: string;
  sort?: string;
}): Promise<PromptListResponse> {
  const sp = new URLSearchParams();
  if (params?.category && params.category !== "all") sp.set("category", params.category);
  if (params?.mode && params.mode !== "all") sp.set("mode", params.mode);
  if (params?.source && params.source !== "all") sp.set("source", params.source);
  if (params?.q?.trim()) sp.set("q", params.q.trim());
  if (params?.sort) sp.set("sort", params.sort);
  const qs = sp.toString();
  if (!params?.q?.trim()) {
    let cache = promptPlazaCaches.get(qs);
    if (!cache) {
      cache = createIdentityReadCache(30000, async () => {
        const res = await adminFetch(`/admin/api/v1/prompts${qs ? `?${qs}` : ""}`);
        const data = await res.json();
        if (!res.ok) {
          throw new Error(data?.error?.message || `Fetch prompts failed: HTTP ${res.status}`);
        }
        return data;
      });
      promptPlazaCaches.set(qs, cache);
    }
    const res = await cache.get();
    if (res.sync_status?.running) cache.invalidate();
    return res;
  }
  const res = await adminFetch(`/admin/api/v1/prompts${qs ? `?${qs}` : ""}`);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Fetch prompts failed: HTTP ${res.status}`);
  }
  return data;
}

export async function triggerPromptPlazaSync(): Promise<{
  ok: boolean;
  sync_status: PromptSyncStatus;
}> {
  promptPlazaCaches.forEach((c) => c.invalidate());
  const res = await adminFetch("/admin/api/v1/prompts/sync", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ wait: false }),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Prompt sync failed: HTTP ${res.status}`);
  }
  return data;
}

export async function expandImagePrompt(
  req: PromptExpandRequest
): Promise<PromptExpandResponse> {
  const res = await adminFetch("/admin/api/v1/prompts/expand", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Prompt expand failed: HTTP ${res.status}`);
  }
  return data;
}

export interface VideoPromptExpandRequest {
  prompt: string;
  action?: "expand" | "polish";
  camera_style?: string;
  model?: string;
  duration?: number;
  has_image?: boolean;
}

export interface VideoPromptExpandResponse {
  title_zh: string;
  camera_move: string;
  prompt_zh: string;
  prompt_en: string;
  action: "expand" | "polish" | string;
  source: string;
}

export async function expandVideoPrompt(
  req: VideoPromptExpandRequest,
  signal?: AbortSignal,
): Promise<VideoPromptExpandResponse> {
  const res = await adminFetch("/admin/api/v1/prompts/video-expand", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(req),
    signal,
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Video prompt expand failed: HTTP ${res.status}`);
  }
  return data;
}

// ─── 持久化画廊 API (Server-side Gallery) ──────────────────────────

export interface ServerGalleryWork {
  id: string;
  prompt: string;
  revised_prompt?: string;
  model: string;
  size: string;
  quality?: string;
  mode?: "generations" | "edits";
  category?: "general" | "character_portrait" | "scene_anchor" | "storyboard_frame" | "reference";
  source?: string;
  project_id?: string;
  project_title?: string;
  role_name?: string;
  shot_index?: number;
  batch_id?: string;
  derived_from?: string[];
  tags?: string[];
  storage_type: "local" | "s3" | "blob" | "remote";
  file_path?: string;
  url: string;
  file_size?: number;
  mime_type?: string;
  latency_ms?: number;
  is_favorite: boolean;
  client_ip?: string;
  created_at: string;
  updated_at?: string;
}

export interface FetchGalleryOptions {
  page?: number;
  pageSize?: number;
  model?: string;
  favorite?: boolean;
  q?: string;
  category?: string;
  source?: string;
  projectId?: string;
  batchId?: string;
}

const galleryReadCaches = new Map<string, ReturnType<typeof createIdentityReadCache<{ items: ServerGalleryWork[]; total: number; page: number; page_size: number }>>>();

function invalidateGalleryReadCaches(): void {
  galleryReadCaches.forEach((c) => c.invalidate());
}

export async function fetchServerGallery(
  options?: FetchGalleryOptions
): Promise<{ items: ServerGalleryWork[]; total: number; page: number; page_size: number }> {
  const params = new URLSearchParams();
  if (options?.page) params.set("page", String(options.page));
  if (options?.pageSize) params.set("page_size", String(options.pageSize));
  if (options?.model && options.model !== "all") params.set("model", options.model);
  if (options?.favorite) params.set("favorite", "true");
  if (options?.q?.trim()) params.set("q", options.q.trim());
  if (options?.category && options.category !== "all") params.set("category", options.category);
  if (options?.source && options.source !== "all") params.set("source", options.source);
  if (options?.projectId) params.set("project_id", options.projectId);
  if (options?.batchId) params.set("batch_id", options.batchId);

  const query = params.toString();
  if (!options?.q?.trim()) {
    let cache = galleryReadCaches.get(query);
    if (!cache) {
      cache = createIdentityReadCache(5000, async () => {
        const res = await adminFetch(`/admin/api/v1/gallery${query ? `?${query}` : ""}`);
        const data = await res.json();
        if (!res.ok) {
          throw new Error(data?.error || `Fetch gallery failed: HTTP ${res.status}`);
        }
        return data;
      });
      galleryReadCaches.set(query, cache);
    }
    return cache.get();
  }
  const res = await adminFetch(`/admin/api/v1/gallery${query ? `?${query}` : ""}`);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Fetch gallery failed: HTTP ${res.status}`);
  }
  return data;
}

export async function saveServerGalleryWork(work: {
  id?: string;
  prompt: string;
  revised_prompt?: string;
  model: string;
  size: string;
  quality?: string;
  mode?: "generations" | "edits";
  category?: string;
  source?: string;
  project_id?: string;
  project_title?: string;
  role_name?: string;
  shot_index?: number;
  batch_id?: string;
  derived_from?: string[];
  tags?: string[];
  b64_json?: string;
  url?: string;
  latency_ms?: number;
  is_favorite?: boolean;
  timestamp?: number;
}): Promise<ServerGalleryWork> {
  const res = await adminFetch("/admin/api/v1/gallery", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(work),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Save work failed: HTTP ${res.status}`);
  }
  return data;
}

export async function batchMigrateServerGallery(items: Array<{
  id?: string;
  prompt: string;
  revised_prompt?: string;
  model: string;
  size: string;
  quality?: string;
  mode?: "generations" | "edits";
  category?: string;
  source?: string;
  project_id?: string;
  project_title?: string;
  role_name?: string;
  shot_index?: number;
  batch_id?: string;
  derived_from?: string[];
  tags?: string[];
  b64_json?: string;
  url?: string;
  latency_ms?: number;
  is_favorite?: boolean;
  timestamp?: number;
}>): Promise<{ migrated: number; skipped: number; total: number }> {
  const res = await adminFetch("/admin/api/v1/gallery/batch-migrate", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ items }),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Batch migrate failed: HTTP ${res.status}`);
  }
  return data;
}

export async function updateServerGalleryMetadata(
  id: string,
  metadata: { category?: string; tags?: string[] },
): Promise<ServerGalleryWork> {
  invalidateGalleryReadCaches();
  const res = await adminFetch(`/admin/api/v1/gallery/${encodeURIComponent(id)}/metadata`, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(metadata),
  });
  const data = await res.json();
  if (!res.ok) throw new Error(data?.error || `Update gallery metadata failed: HTTP ${res.status}`);
  return data;
}

export async function toggleServerGalleryFavorite(
  id: string,
  isFavorite?: boolean
): Promise<ServerGalleryWork> {
  invalidateGalleryReadCaches();
  const res = await adminFetch(`/admin/api/v1/gallery/${encodeURIComponent(id)}/favorite`, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(typeof isFavorite === "boolean" ? { is_favorite: isFavorite } : {}),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Toggle favorite failed: HTTP ${res.status}`);
  }
  return data;
}

export async function deleteServerGalleryWork(id: string): Promise<void> {
  invalidateGalleryReadCaches();
  const res = await adminFetch(`/admin/api/v1/gallery/${encodeURIComponent(id)}`, {
    method: "DELETE",
  });
  if (!res.ok) {
    const data = await res.json().catch(() => ({}));
    throw new Error(data?.error || `Delete work failed: HTTP ${res.status}`);
  }
}

export async function clearServerGallery(): Promise<number> {
  invalidateGalleryReadCaches();
  const res = await adminFetch("/admin/api/v1/gallery", {
    method: "DELETE",
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Clear gallery failed: HTTP ${res.status}`);
  }
  return data?.deleted_count || 0;
}

// ─── 持久化会话历史 API (Server-side Chat) ──────────────────────────

export interface ServerChatMessage {
  id: string;
  conversation_id?: string;
  parent_id?: string;
  session_key?: string;
  role: "user" | "assistant" | "system";
  content: string;
  parts_json?: string;
  attachments_json?: string;
  metadata_json?: string;
  status_json?: string;
  model?: string;
  openui_mode?: boolean;
  skill?: string;
  tokens_prompt?: number;
  tokens_comp?: number;
  latency_ms?: number;
  citations?: string;
  created_at?: string;
}

export interface ServerConversation {
  id: string;
  title: string;
  model: string;
  system_prompt?: string;
  preset_id?: string;
  head_message_id?: string;
  custom_json?: string;
  is_pinned: boolean;
  is_archived: boolean;
  tags?: string;
  message_count: number;
  created_at: string;
  updated_at: string;
}

export interface ChatAgentSettings {
  provider?: string;
  images: boolean;
  tools: boolean;
  memory: "branch" | "recent" | "single";
  knowledge?: string;
}

export interface ServerChatPreset {
  revision?: number;
  settings?: ChatAgentSettings;
  id: string;
  name: string;
  description: string;
  icon: string;
  system_prompt: string;
  default_model?: string;
  is_builtin: boolean;
  sort_order: number;
  created_at?: string;
  updated_at?: string;
}

export interface ServerSearchHit {
  conversation_id: string;
  conversation_title: string;
  message_id: string;
  role: string;
  snippet: string;
  created_at: string;
}

// ─── 专业 AI 对话工作台 API ──────────────────────────────────────────

export async function fetchServerConversations(
  page = 1,
  limit = 30,
  q = "",
  archived: boolean | "all" = false
): Promise<{ conversations: ServerConversation[]; total: number; page: number; limit: number }> {
  const params = new URLSearchParams({
    page: String(page),
    limit: String(limit),
  });
  if (q.trim()) params.set("q", q.trim());
  if (archived === "all") params.set("archived", "all");
  else if (archived) params.set("archived", "1");

  const res = await adminFetch(`/admin/api/v1/chat/conversations?${params.toString()}`);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Fetch conversations failed: HTTP ${res.status}`);
  }
  return data;
}

export async function createServerConversation(payload: {
  id?: string;
  title?: string;
  model?: string;
  system_prompt?: string;
  preset_id?: string;
  head_message_id?: string;
  custom_json?: string;
  is_pinned?: boolean;
}): Promise<ServerConversation> {
  const res = await adminFetch("/admin/api/v1/chat/conversations", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Create conversation failed: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchServerConversationDetail(
  id: string
): Promise<{ conversation: ServerConversation; messages: ServerChatMessage[] }> {
  const res = await adminFetch(`/admin/api/v1/chat/conversations/${encodeURIComponent(id)}`);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Fetch conversation failed: HTTP ${res.status}`);
  }
  return data;
}

export async function updateServerConversation(
  id: string,
  updates: {
    title?: string;
    model?: string;
    system_prompt?: string;
    preset_id?: string;
    head_message_id?: string;
    custom_json?: string;
    is_pinned?: boolean;
    is_archived?: boolean;
    tags?: string;
  }
): Promise<ServerConversation> {
  const res = await adminFetch(`/admin/api/v1/chat/conversations/${encodeURIComponent(id)}`, {
    method: "PATCH",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(updates),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Update conversation failed: HTTP ${res.status}`);
  }
  return data;
}

export async function deleteServerConversation(id: string): Promise<void> {
  const res = await adminFetch(`/admin/api/v1/chat/conversations/${encodeURIComponent(id)}`, {
    method: "DELETE",
  });
  if (!res.ok) {
    const data = await res.json().catch(() => ({}));
    throw new Error(data?.error || `Delete conversation failed: HTTP ${res.status}`);
  }
}

export interface ServerChatMessagePayload {
  id?: string;
  parentId?: string;
  role: string;
  content: string;
  partsJson?: string;
  attachmentsJson?: string;
  metadataJson?: string;
  statusJson?: string;
  model?: string;
  openuiMode?: boolean;
  skill?: string;
  tokensPrompt?: number;
  tokensComp?: number;
  latencyMs?: number;
  citations?: string;
  timestamp?: number;
}

export async function appendServerConversationMessage(
  id: string,
  message: ServerChatMessagePayload,
  moveHead = true
): Promise<{ success: boolean; conversation_id: string; message: ServerChatMessage }> {
  const res = await adminFetch(`/admin/api/v1/chat/conversations/${encodeURIComponent(id)}/messages/append`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ message, move_head: moveHead }),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data?.error || `Append message failed: HTTP ${res.status}`);
  }
  return data;
}

export async function saveServerConversationMessages(
  id: string,
  messages: ServerChatMessagePayload[],
  headMessageId?: string
): Promise<void> {
  const res = await adminFetch(`/admin/api/v1/chat/conversations/${encodeURIComponent(id)}/messages`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ messages, head_message_id: headMessageId }),
  });
  if (!res.ok) {
    const data = await res.json().catch(() => ({}));
    throw new Error(data?.error || `Save messages failed: HTTP ${res.status}`);
  }
}

export async function deleteServerConversationMessage(convId: string, msgId: string): Promise<void> {
  const res = await adminFetch(
    `/admin/api/v1/chat/conversations/${encodeURIComponent(convId)}/messages/${encodeURIComponent(msgId)}`,
    { method: "DELETE" }
  );
  if (!res.ok) {
    const data = await res.json().catch(() => ({}));
    throw new Error(data?.error || `Delete message failed: HTTP ${res.status}`);
  }
}

export async function searchServerChat(
  q: string,
  limit = 20
): Promise<{ query: string; hits: ServerSearchHit[]; count: number }> {
  const res = await adminFetch(`/admin/api/v1/chat/search?q=${encodeURIComponent(q)}&limit=${limit}`);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Search chat failed: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchServerChatPresets(): Promise<ServerChatPreset[]> {
  const res = await adminFetch("/admin/api/v1/chat/presets");
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Fetch presets failed: HTTP ${res.status}`);
  }
  return data?.presets || [];
}

export type ChatPresetRevision = Omit<ServerChatPreset, "id" | "is_builtin" | "icon" | "sort_order" | "created_at">;

export async function fetchPresetVersions(id: string): Promise<{ revision: number; versions: ChatPresetRevision[] }> {
  const res = await adminFetch(`/admin/api/v1/chat/presets/${encodeURIComponent(id)}/versions`, { cache: "no-store" });
  if (!res.ok) throw new Error("读取版本失败");
  const data = await res.json();
  return { revision: data.revision, versions: data.versions || [] };
}

export class PresetConflictError extends Error {}

export async function saveServerChatPreset(preset: Partial<ServerChatPreset>): Promise<ServerChatPreset> {
  const res = await adminFetch("/admin/api/v1/chat/presets", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(preset),
  });
  const data = await res.json();
  if (!res.ok) {
    if (res.status === 409 || res.status === 404) throw new PresetConflictError();
    throw new Error(data?.error || `Save preset failed: HTTP ${res.status}`);
  }
  return data;
}

export async function deleteServerChatPreset(id: string): Promise<void> {
  const res = await adminFetch(`/admin/api/v1/chat/presets/${encodeURIComponent(id)}`, {
    method: "DELETE",
  });
  if (!res.ok) {
    const data = await res.json().catch(() => ({}));
    throw new Error(data?.error || `Delete preset failed: HTTP ${res.status}`);
  }
}

export async function exportServerConversationMarkdown(id: string): Promise<string> {
  const res = await adminFetch(`/admin/api/v1/chat/conversations/${encodeURIComponent(id)}/export?format=markdown`);
  if (!res.ok) {
    throw new Error(`Export markdown failed: HTTP ${res.status}`);
  }
  return res.text();
}

export async function importServerConversations(payload: any): Promise<{ success: boolean; imported_count: number }> {
  const res = await adminFetch("/admin/api/v1/chat/conversations/import", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Import conversations failed: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchServerChatMessages(
  sessionKey = "default"
): Promise<ServerChatMessage[]> {
  const res = await adminFetch(`/admin/api/v1/chat/messages?session_key=${encodeURIComponent(sessionKey)}`);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Fetch chat failed: HTTP ${res.status}`);
  }
  return data?.messages || [];
}

export async function saveServerChatMessages(
  messages: Array<{
    id?: string;
    role: string;
    content: string;
    openuiMode?: boolean;
    skill?: string;
    timestamp?: number;
  }>,
  sessionKey = "default"
): Promise<void> {
  const res = await adminFetch("/admin/api/v1/chat/messages", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      session_key: sessionKey,
      messages,
    }),
  });
  if (!res.ok) {
    const data = await res.json().catch(() => ({}));
    throw new Error(data?.error || `Save chat failed: HTTP ${res.status}`);
  }
}

export async function clearServerChatMessages(sessionKey = "default"): Promise<void> {
  const res = await adminFetch(`/admin/api/v1/chat/messages?session_key=${encodeURIComponent(sessionKey)}`, {
    method: "DELETE",
  });
  if (!res.ok) {
    const data = await res.json().catch(() => ({}));
    throw new Error(data?.error || `Clear chat failed: HTTP ${res.status}`);
  }
}

// ─── 持久化提示词广场收藏 API (Server-side Prompt Favorites) ─────────

const promptFavoritesReadCache = createIdentityReadCache(15000, async (): Promise<string[]> => {
  const res = await adminFetch("/admin/api/v1/prompts/favorites");
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Fetch prompt favorites failed: HTTP ${res.status}`);
  }
  return data?.favorite_ids || [];
});

export function fetchServerPromptFavorites(): Promise<string[]> {
  return promptFavoritesReadCache.get();
}

export async function toggleServerPromptFavorite(id: string): Promise<string[]> {
  promptFavoritesReadCache.invalidate();
  const res = await adminFetch("/admin/api/v1/prompts/favorites/toggle", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ id }),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Toggle prompt favorite failed: HTTP ${res.status}`);
  }
  return data?.favorite_ids || [];
}

export async function syncServerPromptFavorites(ids: string[]): Promise<string[]> {
  promptFavoritesReadCache.invalidate();
  const res = await adminFetch("/admin/api/v1/prompts/favorites/sync", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ ids }),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Sync prompt favorites failed: HTTP ${res.status}`);
  }
  return data?.favorite_ids || [];
}

// ─── 免费多模态 API (TTS / 声音克隆 / 声音设计 / AI 视频生成) ─────────────

const voicesReadCache = createIdentityReadCache(30000, async (): Promise<VoicesCatalogResponse> => {
  const res = await adminFetch("/admin/api/v1/audio/voices");
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Fetch voices failed: HTTP ${res.status}`);
  }
  return data;
});

export function fetchVoices(): Promise<VoicesCatalogResponse> {
  return voicesReadCache.get();
}

export async function synthesizeSpeechWithMeta(
  input: string,
  voice = "zh-CN-XiaoxiaoNeural",
  speed = 1.0,
  model = "tts-1",
  signal?: AbortSignal,
  options?: { allowFallback?: boolean; preferProvider?: string },
): Promise<SynthesizeSpeechMeta> {
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
  };
  if (options?.allowFallback) {
    headers["X-Allow-Fallback"] = "true";
  }
  if (options?.preferProvider) {
    headers["X-Prefer-Provider"] = options.preferProvider;
  }
  const res = await adminFetch("/admin/api/v1/audio/speech", {
    method: "POST",
    headers,
    signal,
    body: JSON.stringify({
      model: model || "tts-1",
      input,
      voice,
      response_format: "mp3",
      speed,
    }),
  });
  if (!res.ok) {
    let errMsg = `TTS synthesis failed: HTTP ${res.status}`;
    try {
      const errJson = await res.json();
      errMsg = errJson?.error?.message || errJson?.error || errMsg;
    } catch {
      // ignore
    }
    throw new Error(errMsg);
  }
  const blob = await res.blob();
  return {
    blob,
    provider: res.headers.get("X-TTS-Provider") || "",
    voice: res.headers.get("X-TTS-Voice") || voice,
    fallback: res.headers.get("X-TTS-Fallback") === "true",
    fallbackReason: res.headers.get("X-TTS-Fallback-Reason") || undefined,
  };
}

export async function synthesizeSpeech(
  input: string,
  voice = "zh-CN-XiaoxiaoNeural",
  speed = 1.0,
  model = "tts-1",
  signal?: AbortSignal,
): Promise<Blob> {
  const result = await synthesizeSpeechWithMeta(input, voice, speed, model, signal);
  return result.blob;
}

export function getVoicePreviewUrl(voiceId: string): string {
  const trimmed = voiceId.trim();
  if (trimmed.includes("/")) {
    return `/admin/api/v1/audio/voice-preview?id=${encodeURIComponent(trimmed)}`;
  }
  return `/admin/api/v1/audio/voices/${encodeURIComponent(trimmed)}/preview`;
}

export async function fetchVoicePreview(
  voiceId: string,
  previewUrl?: string,
  signal?: AbortSignal,
): Promise<{ blob: Blob; cacheStatus: string; provider: string; voice: string }> {
  let targetUrl = previewUrl || getVoicePreviewUrl(voiceId);
  if (targetUrl.startsWith("/v1/audio/")) {
    targetUrl = `/admin/api/v1/audio/${targetUrl.slice("/v1/audio/".length)}`;
  }
  const isAdminRoute = targetUrl.startsWith("/admin/api/v1/");
  const res = isAdminRoute ? await adminFetch(targetUrl, { signal }) : await fetch(targetUrl, { signal });
  if (!res.ok) {
    let errMsg = `试听请求失败: HTTP ${res.status}`;
    try {
      const errJson = await res.json();
      errMsg = errJson?.error?.message || errJson?.error || errMsg;
    } catch {
      // ignore
    }
    throw new Error(errMsg);
  }
  return {
    blob: await res.blob(),
    cacheStatus: res.headers.get("X-Voice-Cache") || "miss",
    provider: res.headers.get("X-TTS-Provider") || "",
    voice: res.headers.get("X-TTS-Voice") || voiceId,
  };
}

export async function pullLocalVoices(options?: {
  voices?: string[];
  include_samples?: boolean;
  refresh_live?: boolean;
  force?: boolean;
  limit?: number;
}): Promise<PullLocalVoicesResult> {
  const res = await adminFetch("/admin/api/v1/audio/voices/pull-local", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      include_samples: options?.include_samples ?? true,
      refresh_live: options?.refresh_live ?? true,
      force: options?.force ?? false,
      limit: options?.limit ?? 24,
      ...(options?.voices ? { voices: options.voices } : {}),
    }),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || data?.error || `Pull local voices failed: HTTP ${res.status}`);
  }
  return data;
}

export async function voiceDesign(
  voicePrompt: string,
  previewText?: string,
  preferredName?: string,
): Promise<{ voice_id: string; preview_url: string }> {
  const res = await adminFetch("/admin/api/v1/audio/voices/design", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      voice_prompt: voicePrompt,
      preview_text: previewText || "各位听众朋友，大家好，这是我的定制音色测试。",
      preferred_name: preferredName || "custom_voice",
    }),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Voice design failed: HTTP ${res.status}`);
  }
  return data;
}

export async function voiceClone(
  audioUrl: string,
  prefix?: string,
): Promise<{ voice_id: string }> {
  const res = await adminFetch("/admin/api/v1/audio/voices/clone", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      audio_url: audioUrl,
      prefix: prefix || "clone_voice",
    }),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Voice clone failed: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchVideoModels(): Promise<VideoModelInfo[]> {
  const res = await adminFetch("/admin/api/v1/videos/models");
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Fetch video models failed: HTTP ${res.status}`);
  }
  return data.data || [];
}

export async function submitVideo(
  prompt: string,
  imageUrl?: string,
  duration = 5,
  model = "THUDM/CogVideoX-5b",
  audioUrl?: string,
  options?: {
    noMockFallback?: boolean;
    aspectRatio?: string;
    projectId?: string;
    projectTitle?: string;
    roleName?: string;
    shotIndex?: number;
    source?: string;
    batchId?: string;
    derivedFrom?: string[];
    parentTaskId?: string;
    rootTaskId?: string;
    seriesId?: string;
    episodeId?: string;
    episodeNumber?: number;
    shotId?: string;
    scopeKey?: string;
    museSessionMode?: "auto" | "sidechat" | "master" | string;
    workspaceDir?: string;
    workspaceRefs?: string[];
    requiredVaultAssetIds?: string[];
    museBindingId?: string;
    preferredAccountId?: string;
  },
): Promise<{
  task_id: string;
  status: string;
  provider?: string;
  local_url?: string;
  project_id?: string;
  project_title?: string;
  role_name?: string;
  shot_index?: number;
  source?: string;
  batch_id?: string;
  derived_from?: string[];
  series_id?: string;
  episode_id?: string;
  shot_id?: string;
  muse_binding_id?: string;
  muse_session_role?: string;
  muse_workspace_dir?: string;
}> {
  const res = await adminFetch("/admin/api/v1/videos/generations", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      model,
      prompt,
      image_url: imageUrl,
      audio_url: audioUrl,
      duration,
      aspect_ratio: options?.aspectRatio,
      no_mock_fallback: Boolean(options?.noMockFallback),
      project_id: options?.projectId,
      project_title: options?.projectTitle,
      role_name: options?.roleName,
      shot_index: options?.shotIndex,
      source: options?.source,
      batch_id: options?.batchId,
      derived_from: options?.derivedFrom,
      parent_task_id: options?.parentTaskId,
      root_task_id: options?.rootTaskId,
      series_id: options?.seriesId,
      episode_id: options?.episodeId,
      episode_number: options?.episodeNumber,
      shot_id: options?.shotId,
      scope_key: options?.scopeKey,
      muse_session_mode: options?.museSessionMode,
      workspace_dir: options?.workspaceDir,
      workspace_refs: options?.workspaceRefs,
      required_vault_asset_ids: options?.requiredVaultAssetIds,
      muse_binding_id: options?.museBindingId,
      preferred_account_id: options?.preferredAccountId,
      wait: false,
    }),
  });
  const data = await res.json();
  if (!res.ok) {
    const err = new Error(data?.error?.message || `Submit video failed: HTTP ${res.status}`) as Error & {
      code?: string;
      status?: number;
      provider?: string;
    };
    err.code = data?.error?.code;
    err.status = res.status;
    err.provider = data?.error?.provider;
    throw err;
  }
  return data;
}

export async function getVideoTask(taskId: string): Promise<VideoTask> {
  const res = await adminFetch(`/admin/api/v1/videos/tasks/${encodeURIComponent(taskId)}`);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Get video task failed: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchVideoTasks(): Promise<{ tasks: VideoTask[]; total: number }> {
  const res = await adminFetch("/admin/api/v1/multimodal/video-tasks");
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Fetch video tasks failed: HTTP ${res.status}`);
  }
  return data;
}

export async function deleteVideoTask(taskId: string): Promise<void> {
  const res = await adminFetch(`/admin/api/v1/multimodal/video-tasks/${encodeURIComponent(taskId)}`, {
    method: "DELETE",
  });
  if (!res.ok) {
    const data = await res.json().catch(() => ({}));
    throw new Error(data?.error || `Delete video task failed: HTTP ${res.status}`);
  }
}

export async function clearFailedVideoTasks(): Promise<{ deleted_count: number }> {
  const res = await adminFetch("/admin/api/v1/multimodal/video-tasks?status=FAILED", {
    method: "DELETE",
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data?.error || `Clear failed video tasks failed: HTTP ${res.status}`);
  }
  return data;
}

export async function rescueVideoTask(
  taskId: string
): Promise<{ task: VideoTask; message?: string }> {
  const res = await adminFetch(
    `/admin/api/v1/multimodal/video-tasks/${encodeURIComponent(taskId)}/rescue`,
    { method: "POST" }
  );
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data?.error || `Rescue video task failed: HTTP ${res.status}`);
  }
  return data;
}

export interface ProviderChannel {
  id: string;
  provider_id: string;
  channel_name: string;
  auth_type: string;
  credential: string;
  status: string;
  is_free_tier: boolean;
  capabilities: string;
  description: string;
  created_at: string;
  updated_at: string;
}

export async function fetchProviderChannels(): Promise<{ channels: ProviderChannel[]; total: number }> {
  const res = await adminFetch("/admin/api/v1/providers/channels");
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Fetch provider channels failed: HTTP ${res.status}`);
  }
  return data;
}

export interface AudioHistoryItem {
  id: string;
  voice_id: string;
  voice_name: string;
  provider: string;
  input_text: string;
  speed: number;
  format: string;
  audio_url: string;
  duration: number;
  project_id?: string;
  project_title?: string;
  role_name?: string;
  shot_index?: number;
  source?: string;
  batch_id?: string;
  derived_from?: string[];
  created_at: string;
}

export async function fetchAudioHistory(): Promise<{ records: AudioHistoryItem[]; total: number }> {
  const res = await adminFetch("/admin/api/v1/audio/history");
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Fetch audio history failed: HTTP ${res.status}`);
  }
  return data;
}

// ─── 跨媒体作品聚合与单作品血缘查询 API (ADR-0027 只读接口) ────────────

export type WorkKind = "image" | "video" | "audio";

export interface WorkVersionSummary {
  id: string;
  revision: number;
  status?: string;
  url?: string;
  thumb_url?: string;
  created_at: string;
}

export interface WorkNode {
  id: string;
  kind: WorkKind;
  ref: string;
  title?: string;
  prompt?: string;
  model?: string;
  provider?: string;
  url?: string;
  thumb_url?: string;
  category?: string;
  label?: string;
  source?: string;
  status?: string;
  project_id?: string;
  project_title?: string;
  role_name?: string;
  shot_index?: number;
  batch_id?: string;
  root_task_id?: string;
  parent_task_id?: string;
  revision?: number;
  version_count?: number;
  versions?: WorkVersionSummary[];
  duration?: number;
  derived_from?: string[];
  created_at: string;
}

export interface WorkProjectSummary {
  project_id: string;
  project_title: string;
  cover_urls: string[];
  image_count: number;
  video_count: number;
  audio_count: number;
  total_count: number;
  latest_at?: string;
}

export interface WorkProjectListResponse {
  projects: WorkProjectSummary[];
  unassigned: WorkProjectSummary;
  total_projects: number;
}

export interface WorkProjectRow {
  row_key: string;
  row_type: "role" | "shot" | "ungrouped";
  label: string;
  role_name?: string;
  shot_index?: number;
  items: WorkNode[];
}

export interface WorkProjectDetailResponse {
  project_id: string;
  project_title: string;
  cover_urls: string[];
  image_count: number;
  video_count: number;
  audio_count: number;
  total_count: number;
  latest_at?: string;
  rows: WorkProjectRow[];
}

export interface WorkLineageResponse {
  work: WorkNode;
  project_id?: string;
  project_title?: string;
  role_name?: string;
  shot_index?: number;
  sources: WorkNode[];
  derivatives: WorkNode[];
}

export async function fetchWorkProjects(): Promise<WorkProjectListResponse> {
  const res = await adminFetch("/admin/api/v1/works/projects");
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Fetch work projects failed: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchWorkProjectDetail(projectId: string): Promise<WorkProjectDetailResponse> {
  const res = await adminFetch(`/admin/api/v1/works/projects/${encodeURIComponent(projectId)}`);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Fetch work project detail failed: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchWorkLineage(kind: WorkKind, id: string): Promise<WorkLineageResponse> {
  const res = await adminFetch(
    `/admin/api/v1/works/${encodeURIComponent(kind)}/${encodeURIComponent(id)}/lineage`,
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Fetch work lineage failed: HTTP ${res.status}`);
  }
  return data;
}

export interface OpsLogEntry {
  id: string;
  timestamp: string;
  source: "backend" | "frontend";
  level: "error" | "warn" | "info" | "debug";
  module?: string;
  message: string;
  detail?: string;
  page?: string;
}

export interface OpsLogSummary {
  capacity: number;
  buffered_count: number;
  total_backend: number;
  total_frontend: number;
  error_count: number;
  warn_count: number;
}

export interface OpsLogsResponse {
  summary: OpsLogSummary;
  entries: OpsLogEntry[];
}

export async function fetchOpsLogs(params?: {
  source?: string;
  level?: string;
  q?: string;
  limit?: number;
}): Promise<OpsLogsResponse> {
  const sp = new URLSearchParams();
  if (params?.source) sp.set("source", params.source);
  if (params?.level) sp.set("level", params.level);
  if (params?.q) sp.set("q", params.q);
  if (params?.limit) sp.set("limit", String(params.limit));
  const qs = sp.toString();
  const res = await adminFetch(`/admin/api/v1/ops-logs${qs ? `?${qs}` : ""}`);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Fetch ops logs failed: HTTP ${res.status}`);
  }
  return data;
}

export async function clearOpsLogs(): Promise<void> {
  const res = await adminFetch("/admin/api/v1/ops-logs", { method: "DELETE" });
  if (!res.ok) {
    throw new Error(`Clear ops logs failed: HTTP ${res.status}`);
  }
}

export type DramaRoutingPolicy = "free_first" | "quality_first" | "fast";

export interface DramaRecommendedPlan {
  llm_model: string;
  image_model: string;
  tts_voice: string;
  video_model: string;
  fallback_mode: "ken_burns" | string;
}

export interface DramaModelProvider {
  id?: string;
  name?: string;
  status?: string;
  available: boolean;
  active: number;
  models: string[];
  reason?: string;
}

export interface DramaCapabilities {
  llm: {
    available: boolean;
    active: number;
    models: string[];
    providers?: Record<string, DramaModelProvider>;
    reason?: string;
  };
  image: {
    available: boolean;
    edit_available: boolean;
    default_model: string;
    reason?: string;
    providers: Record<string, DramaModelProvider>;
  };
  tts: {
    available: boolean;
    voice_design_available: boolean;
    voice_clone_available: boolean;
    providers: Record<string, { available: boolean; active?: number; zero_config?: boolean }>;
  };
  stt: { available: boolean; active: number; models: string[]; reason?: string };
  video: {
    available: boolean;
    lipsync_available: boolean;
    reason?: string;
    providers: Record<
      string,
      { available: boolean; active: number; models: string[]; supports_i2v: boolean; supports_a2v: boolean }
    >;
  };
  recommended: Record<DramaRoutingPolicy, DramaRecommendedPlan>;
}

export type DramaNodeStatus = "pending" | "running" | "ready" | "stale" | "failed" | "degraded";

export interface DramaNodeStateSchema {
  status: DramaNodeStatus;
  input_hash?: string;
  output?: string;
  locked: boolean;
  attempts: number;
  error?: string;
  status_note?: string;
  task_id?: string;
  model_used?: string;
  updated_at?: string;
}

export interface DramaDialogueLine {
  speaker_id: string;
  text: string;
}

export interface DramaAssetSchema {
  id: string;
  kind: "image" | "audio" | "video";
  shot_node_key?: string;
  url: string;
  sha256?: string;
  model?: string;
  prompt?: string;
  vault_asset_id?: string;
  created_at?: string;
}

export interface DramaOutlineSpec {
  novel_source?: string;
  chapter_range?: string;
  adaptation_notes?: string;
  hook_summary?: string;
  target_duration_sec?: number;
}

export interface DramaPropSpec {
  id: string;
  name: string;
  visual_prompt?: string;
  scale_note?: string;
  state_variants?: string[];
  anchor?: string;
  vault_asset_id?: string;
  continuity_lock?: string;
}

export interface DramaValidationIssue {
  code: string;
  severity: "error" | "warning";
  node_key?: string;
  shot_id?: string;
  message: string;
  hint?: string;
}

export interface DramaValidationReport {
  passed: boolean;
  errors: DramaValidationIssue[];
  warnings: DramaValidationIssue[];
  metrics: {
    total_duration_sec: number;
    target_duration_sec: number;
    character_count: number;
    scene_count: number;
    prop_count: number;
    shot_count: number;
    silent_character_count: number;
    max_dialogue_chars: number;
    opening_hook_present: boolean;
  };
}

export interface DramaJianyingExportResult {
  project_id: string;
  title: string;
  output_dir: string;
  draft_content_path: string;
  draft_meta_path: string;
  srt_path?: string;
  duration_sec: number;
  shot_count: number;
  track_count: number;
  subtitle_count: number;
  video_materials: number;
  audio_materials: number;
}

export interface DramaProjectSchema {
  id: string;
  schema_version: number;
  revision: number;
  series_id?: string;
  episode_number?: number;
  collection_id?: string;
  outline?: DramaOutlineSpec;
  script: {
    title: string;
    outline: string;
    genre: string;
    aspect_ratio: string;
    style: string;
    style_snapshot?: string;
    negative_prompt?: string;
    target_duration_sec?: number;
    routing_policy: string;
    script_model_override?: string;
    image_model_override?: string;
    video_model_override?: string;
    locked_image_provider?: string;
    locked_image_model?: string;
    locked_video_provider?: string;
    locked_video_model?: string;
    audio_route_default?: "hybrid" | "same_pass" | "separate" | string;
    keyframe_candidates?: number;
    allowed_image_providers?: string[];
    allowed_video_providers?: string[];
    allowed_tts_providers?: string[];
    default_tts_engine?: string;
    default_tts_voice_id?: string;
    default_tts_voice_name?: string;
    image_concurrency?: number;
    auto_fallback_ken_burns?: boolean;
    bgm_url?: string;
    bgm_volume?: number;
    show_subtitles?: boolean;
  };
  analysis?: {
    beats?: Array<{ id: string; summary: string; conflict?: string; hook_score?: number }>;
    highlight_beat_ids?: string[];
  };
  characters: Array<{
    id: string;
    name: string;
    role: string;
    avatar_color?: string;
    vault_asset_id?: string;
    appearance_bible: string;
    continuity_locks?: Array<{ lock_id: string; scope?: string; phrase: string }>;
    portrait_prompt?: string;
    voice: { engine: string; id: string; name?: string; speed?: number; pitch?: number; strict?: boolean };
    portrait?: string;
    silent_only?: boolean;
    ref_asset_paths?: string[];
    ref_images?: {
      anchor_full?: string;
      face_close?: string;
      side_view?: string;
      back_view?: string;
    };
  }>;
  scenes: Array<{
    id: string;
    name: string;
    vault_asset_id?: string;
    environment: string;
    lighting: string;
    lighting_variant?: string;
    visual_anchors?: string[];
    anchor?: string;
  }>;
  props?: DramaPropSpec[];
  shots: Array<{
    id: string;
    index: number;
    beat_id?: string;
    scene_id?: string;
    speaker_id?: string;
    dialogue_lines?: DramaDialogueLine[];
    character_ids?: string[];
    prop_ids?: string[];
    hook_note?: string;
    continuous?: boolean;
    shot_type: string;
    camera_move: string;
    action: string;
    dialogue: string;
    audio_route?: "same_pass" | "separate" | string;
    blocking_note?: string;
    continuity_notes?: string;
    polished_video_prompt?: string;
    transition?: string;
    duration_sec: number;
    actual_audio_duration?: number;
    keyframe?: string;
    end_frame?: string;
    reference_asset_ids?: string[];
    candidate_keyframes?: string[];
    audio?: string;
    candidate_audio?: string[];
    video?: string;
    candidate_videos?: string[];
  }>;
  assets: Record<string, DramaAssetSchema>;
  nodes: Record<string, DramaNodeStateSchema>;
  timeline?: {
    duration_sec?: number;
    tracks?: Array<Record<string, unknown>>;
    srt?: string;
    jianying_draft?: unknown;
    jianying_draft_meta?: unknown;
    rendered_mp4?: string;
  };
}

export interface DramaLayoutData {
  positions?: Record<string, { x: number; y: number }>;
  checkpoint_after_cast?: boolean;
  checkpoint_after_keyframes?: boolean;
}

export interface DramaRunLogEntry {
  timestamp: string;
  level: "info" | "success" | "warn" | "error";
  node_key?: string;
  message: string;
}

export interface DramaRunSummary {
  total: number;
  ready: number;
  degraded: number;
  skipped: number;
  running: number;
  failed: number;
  pending: number;
  duration_ms: number;
}

export interface DramaRunRecord {
  id: string;
  project_id: string;
  status: "running" | "completed" | "partial" | "failed" | "cancelled";
  until?: string;
  error?: string;
  logs?: DramaRunLogEntry[];
  summary?: DramaRunSummary;
  created_at?: string;
  updated_at?: string;
  finished_at?: string;
}

export interface DramaRunEvent {
  type: "node.update" | "run.update" | "run.log";
  run_id: string;
  project_id: string;
  node_key?: string;
  node_state?: DramaNodeStateSchema;
  status?: string;
  message?: string;
  log?: DramaRunLogEntry;
  summary?: DramaRunSummary;
  revision?: number;
  timestamp: string;
}

export interface DramaProjectRecord {
  id: string;
  title: string;
  genre: string;
  aspect_ratio: string;
  style_preset: string;
  routing_policy: DramaRoutingPolicy;
  outline: string;
  graph_json: string;
  status: string;
  shot_count: number;
  ready_nodes?: number;
  total_nodes?: number;
  asset_count?: number;
  unused_asset_count?: number;
  has_timeline?: boolean;
  schema_version?: number;
  revision?: number;
  project?: DramaProjectSchema;
  layout?: DramaLayoutData;
  active_run_id?: string;
  latest_run?: DramaRunRecord;
  created_at?: string;
  updated_at?: string;
}

const dramaCapabilitiesReadCache = createIdentityReadCache(15000, async (): Promise<DramaCapabilities> => {
  const res = await adminFetch("/admin/api/v1/drama/capabilities");
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Fetch drama capabilities failed: HTTP ${res.status}`);
  }
  return data;
});

export function fetchDramaCapabilities(): Promise<DramaCapabilities> {
  return dramaCapabilitiesReadCache.get();
}

const dramaProjectsReadCache = createIdentityReadCache(5000, async (): Promise<DramaProjectRecord[]> => {
  const res = await adminFetch("/admin/api/v1/drama/projects");
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Fetch drama projects failed: HTTP ${res.status}`);
  }
  return data.data || [];
});

export function fetchDramaProjects(): Promise<DramaProjectRecord[]> {
  return dramaProjectsReadCache.get();
}

export async function fetchDramaProject(id: string): Promise<DramaProjectRecord> {
  const res = await adminFetch(`/admin/api/v1/drama/projects/${encodeURIComponent(id)}`);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Fetch drama project failed: HTTP ${res.status}`);
  }
  return data;
}

export async function saveDramaProject(
  payload: Partial<DramaProjectRecord> & { id: string; title: string },
  expectedRevision?: number,
): Promise<DramaProjectRecord> {
  dramaProjectsReadCache.invalidate();
  const res = await adminFetch(`/admin/api/v1/drama/projects/${encodeURIComponent(payload.id)}`, {
    method: "PUT",
    headers: {
      "Content-Type": "application/json",
      ...(expectedRevision === undefined ? {} : { "If-Match": `"${expectedRevision}"` }),
    },
    body: JSON.stringify(payload),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Save drama project failed: HTTP ${res.status}`);
  }
  return data;
}

export async function deleteDramaProject(id: string): Promise<void> {
  dramaProjectsReadCache.invalidate();
  const res = await adminFetch(`/admin/api/v1/drama/projects/${encodeURIComponent(id)}`, {
    method: "DELETE",
  });
  if (!res.ok) {
    throw new Error(`Delete drama project failed: HTTP ${res.status}`);
  }
}

export async function cacheDramaMedia(payload: {
  url?: string;
  data_url?: string;
  category?: "images" | "videos" | "audio";
  id?: string;
  mime_type?: string;
}): Promise<{ local_url: string; rel_path?: string; mime_type?: string; cached: boolean }> {
  const res = await adminFetch("/admin/api/v1/drama/media/cache", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Cache drama media failed: HTTP ${res.status}`);
  }
  return data;
}

export async function startDramaRun(
  projectId: string,
  opts?: { targets?: string[]; force?: string[]; until?: string },
): Promise<{ run: DramaRunRecord; already_running: boolean }> {
  const res = await adminFetch(`/admin/api/v1/drama/projects/${encodeURIComponent(projectId)}/runs`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(opts || {}),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Start drama run failed: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchDramaRuns(projectId: string): Promise<DramaRunRecord[]> {
  const res = await adminFetch(`/admin/api/v1/drama/projects/${encodeURIComponent(projectId)}/runs`);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Fetch drama runs failed: HTTP ${res.status}`);
  }
  return data.data || [];
}

export async function fetchDramaRun(projectId: string, runId: string): Promise<DramaRunRecord> {
  const res = await adminFetch(
    `/admin/api/v1/drama/projects/${encodeURIComponent(projectId)}/runs/${encodeURIComponent(runId)}`,
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `Fetch drama run failed: HTTP ${res.status}`);
  }
  return data;
}

export async function lockDramaNode(projectId: string, nodeKey: string): Promise<{ revision: number; project: DramaProjectSchema }> {
  const res = await adminFetch(
    `/admin/api/v1/drama/projects/${encodeURIComponent(projectId)}/nodes/${encodeURIComponent(nodeKey)}/lock`,
    { method: "POST" },
  );
  const data = await res.json();
  if (!res.ok) throw new Error(data?.error || `Lock node failed: HTTP ${res.status}`);
  return data;
}

export async function unlockDramaNode(projectId: string, nodeKey: string): Promise<{ revision: number; project: DramaProjectSchema }> {
  const res = await adminFetch(
    `/admin/api/v1/drama/projects/${encodeURIComponent(projectId)}/nodes/${encodeURIComponent(nodeKey)}/unlock`,
    { method: "POST" },
  );
  const data = await res.json();
  if (!res.ok) throw new Error(data?.error || `Unlock node failed: HTTP ${res.status}`);
  return data;
}

export async function retryDramaNode(projectId: string, nodeKey: string): Promise<{ run: DramaRunRecord; already_running: boolean }> {
  const res = await adminFetch(
    `/admin/api/v1/drama/projects/${encodeURIComponent(projectId)}/nodes/${encodeURIComponent(nodeKey)}/retry`,
    { method: "POST" },
  );
  const data = await res.json();
  if (!res.ok) throw new Error(data?.error || `Retry node failed: HTTP ${res.status}`);
  return data;
}

export async function selectDramaProjectAsset(
  projectId: string,
  nodeKey: string,
  assetId: string,
): Promise<{ revision: number; project: DramaProjectSchema }> {
  const res = await adminFetch(
    `/admin/api/v1/drama/projects/${encodeURIComponent(projectId)}/assets/select`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ node_key: nodeKey, asset_id: assetId }),
    },
  );
  const data = await res.json();
  if (!res.ok) throw new Error(data?.error || `Select asset failed: HTTP ${res.status}`);
  return data;
}

export async function pruneDramaProjectAssets(
  projectId: string,
  deleteStorageFiles = false,
): Promise<{
  revision: number;
  removed_assets: number;
  deleted_files: string[];
  skipped_referenced_files: string[];
  project: DramaProjectSchema;
}> {
  const res = await adminFetch(
    `/admin/api/v1/drama/projects/${encodeURIComponent(projectId)}/assets/prune`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ delete_storage_files: deleteStorageFiles }),
    },
  );
  const data = await res.json();
  if (!res.ok) throw new Error(data?.error || `Prune assets failed: HTTP ${res.status}`);
  return data;
}

export async function validateDramaProject(projectId: string): Promise<DramaValidationReport> {
  const res = await adminFetch(
    `/admin/api/v1/drama/projects/${encodeURIComponent(projectId)}/validate`,
    { method: "GET" },
  );
  const data = await res.json();
  if (!res.ok) throw new Error(data?.error || `Validate project failed: HTTP ${res.status}`);
  return data;
}

export async function exportDramaJianyingDraft(
  projectId: string,
  outputDir?: string,
): Promise<DramaJianyingExportResult> {
  const res = await adminFetch(
    `/admin/api/v1/drama/projects/${encodeURIComponent(projectId)}/export-jianying`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(outputDir ? { output_dir: outputDir } : {}),
    },
  );
  const data = await res.json();
  if (!res.ok) throw new Error(data?.error || `Export Jianying draft failed: HTTP ${res.status}`);
  return data;
}

export function subscribeDramaRunEvents(
  projectId: string,
  runId: string,
  handlers: {
    onEvent: (ev: DramaRunEvent) => void;
    onError?: (err: Error) => void;
    onDone?: () => void;
  },
): () => void {
  const url = `/admin/api/v1/drama/projects/${encodeURIComponent(projectId)}/runs/${encodeURIComponent(runId)}/events`;
  return subscribeAdminEvents(url, handlers);
}

export function subscribeGrokImageQuota(
  onEvent: (quota: Array<GrokImageQuota & { id: string }>) => void,
): () => void {
  return subscribeAdminEvents(
    "/admin/api/v1/providers/grok/pool/image-quota/events",
    { onEvent },
    true,
  );
}

function subscribeAdminEvents<T>(
  url: string,
  handlers: { onEvent: (event: T) => void; onError?: (err: Error) => void; onDone?: () => void },
  reconnect = false,
): () => void {
  const controller = new AbortController();
  let retryTimer: number | undefined;
  let retryDelay = 1000;

  const connect = async () => {
    try {
      const res = await adminFetch(url, {
        signal: controller.signal,
        headers: { Accept: "text/event-stream" },
      });
      if (!res.ok || !res.body || !res.headers.get("content-type")?.includes("text/event-stream")) {
        throw new Error(`SSE stream failed: HTTP ${res.status}`);
      }
      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let buf = "";
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        buf += decoder.decode(value, { stream: true });
        const blocks = buf.split("\n\n");
        buf = blocks.pop() || "";
        for (const block of blocks) {
          const lines = block.split("\n");
          for (const line of lines) {
            if (line.startsWith("data:")) {
              const raw = line.slice(5).trim();
              if (!raw) continue;
              try {
                const ev = JSON.parse(raw) as T;
                retryDelay = 1000;
                handlers.onEvent(ev);
              } catch {
                // ignore malformed chunk
              }
            }
          }
        }
      }
      handlers.onDone?.();
    } catch (err) {
      if (controller.signal.aborted || err instanceof AdminUnauthorizedError) return;
      handlers.onError?.(err instanceof Error ? err : new Error(String(err)));
    }
    if (reconnect && !controller.signal.aborted) {
      retryTimer = window.setTimeout(() => void connect(), retryDelay);
      retryDelay = Math.min(retryDelay * 2, 30_000);
    }
  };
  void connect();

  return () => {
    controller.abort();
    window.clearTimeout(retryTimer);
  };
}

export async function transcribeAudio(
  file: Blob,
  options?: { filename?: string; language?: string; prompt?: string },
): Promise<{ text: string }> {
  const form = new FormData();
  form.append("file", file, options?.filename || "audio.mp3");
  form.append("model", "whisper-1");
  if (options?.language) form.append("language", options.language);
  if (options?.prompt) form.append("prompt", options.prompt);
  const res = await adminFetch("/admin/api/v1/audio/transcriptions", {
    method: "POST",
    body: form,
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Transcribe audio failed: HTTP ${res.status}`);
  }
  return data;
}

// ─── 网页媒体爬虫与跨工坊系统资产库复用 API ─────────────────────────────

export type CrawlerMediaKind = "auto" | "voice" | "image" | "video";

export interface CrawledMediaCandidate {
  id: string;
  media_kind: "voice" | "image" | "video";
  title: string;
  media_url: string;
  source_page?: string;
  source_domain?: string;
  mime_type?: string;
  size_bytes?: number;
  transcript?: string;
  gender?: string;
  locale?: string;
  suggested_role?: string;
  tags?: string[];
}

export interface UnifiedMediaCrawlResponse {
  query: string;
  target_url?: string;
  media_kind: CrawlerMediaKind;
  existing_voices?: VoiceDescriptor[];
  existing_images?: ServerGalleryWork[];
  existing_videos?: VideoTask[];
  candidates: CrawledMediaCandidate[];
  warnings?: string[];
}

export interface UnifiedMediaImportResponse {
  media_kind: "voice" | "image" | "video";
  id: string;
  local_url: string;
  status: string;
  target_view?: string;
  voice?: VoiceDescriptor;
  custom_voice?: {
    id: string;
    name: string;
    role?: string;
    clone_status: string;
    clone_engine?: string;
    cloned_voice_id?: string;
    error?: string;
  };
  work?: ServerGalleryWork;
  task?: VideoTask;
}

export interface SystemAssetsResponse {
  query?: string;
  kind?: string;
  custom_voices?: VoiceDescriptor[];
  short_drama_voices?: VoiceDescriptor[];
  images?: ServerGalleryWork[];
  videos?: VideoTask[];
}

export async function crawlMedia(params: {
  query?: string;
  url?: string;
  media_kind?: CrawlerMediaKind;
  limit?: number;
}): Promise<UnifiedMediaCrawlResponse> {
  const res = await adminFetch("/admin/api/v1/media/crawl", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      query: params.query || "",
      url: params.url || "",
      media_kind: params.media_kind || "auto",
      limit: params.limit ?? 12,
    }),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Media crawl failed: HTTP ${res.status}`);
  }
  return data;
}

export async function importCrawledMedia(params: {
  media_kind: "voice" | "image" | "video";
  url: string;
  source_page?: string;
  title?: string;
  role?: string;
  transcript?: string;
  gender?: string;
  locale?: string;
  tags?: string[];
  clone_engine?: "auto" | "siliconflow" | "dashscope" | "cache_only";
}): Promise<UnifiedMediaImportResponse> {
  const res = await adminFetch("/admin/api/v1/media/crawl-import", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(params),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Import crawled media failed: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchSystemMediaAssets(
  kind: CrawlerMediaKind = "auto",
  query = "",
): Promise<SystemAssetsResponse> {
  const sp = new URLSearchParams({ kind });
  if (query.trim()) sp.set("q", query.trim());
  const res = await adminFetch(`/admin/api/v1/media/assets?${sp.toString()}`);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Fetch system assets failed: HTTP ${res.status}`);
  }
  return data;
}

export async function cloneCustomVoice(
  id: string,
  params?: { clone_engine?: "auto" | "siliconflow" | "dashscope"; transcript?: string },
): Promise<{ status: string; voice: VoiceDescriptor; custom_voice?: { error?: string } }> {
  const res = await adminFetch(`/admin/api/v1/audio/voices/custom/${encodeURIComponent(id)}/clone`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(params || {}),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Clone custom voice failed: HTTP ${res.status}`);
  }
  return data;
}

export async function deleteCustomVoice(id: string): Promise<void> {
  const res = await adminFetch(`/admin/api/v1/audio/voices/custom/${encodeURIComponent(id)}`, {
    method: "DELETE",
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `Delete custom voice failed: HTTP ${res.status}`);
  }
}



// ─── 网关路由分组与 API Key 类型与接口 ────────────────────────

export interface GatewayGroup {
  id: string;
  name: string;
  provider: string;
  account_types: string[];
  account_ids: string[];
  model_allowlist: string[];
  model_aliases: Record<string, string>;
  fallback_group_id?: string;
  enabled: boolean;
  created_at?: string;
  updated_at?: string;
}

export interface GatewayKey {
  id: string;
  name: string;
  prefix: string;
  group_id: string;
  rpm: number;
  max_concurrent: number;
  enabled: boolean;
  total_requests: number;
  failed_requests: number;
  last_used_at?: string;
  created_at?: string;
  updated_at?: string;
}

export async function fetchGatewayGroups(): Promise<{ groups: GatewayGroup[] }> {
  const res = await adminFetch("/admin/api/v1/gateway/groups");
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `获取网关分组失败: HTTP ${res.status}`);
  }
  return data;
}

export async function createGatewayGroup(
  group: Partial<GatewayGroup>
): Promise<GatewayGroup> {
  const res = await adminFetch("/admin/api/v1/gateway/groups", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(group),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `创建网关分组失败: HTTP ${res.status}`);
  }
  return data;
}

export async function updateGatewayGroup(
  id: string,
  group: Partial<GatewayGroup>
): Promise<GatewayGroup> {
  const res = await adminFetch(`/admin/api/v1/gateway/groups/${encodeURIComponent(id)}`, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(group),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `更新网关分组失败: HTTP ${res.status}`);
  }
  return data;
}

export async function deleteGatewayGroup(id: string): Promise<void> {
  const res = await adminFetch(`/admin/api/v1/gateway/groups/${encodeURIComponent(id)}`, {
    method: "DELETE",
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `删除网关分组失败: HTTP ${res.status}`);
  }
}

export async function fetchGatewayKeys(): Promise<{ keys: GatewayKey[] }> {
  const res = await adminFetch("/admin/api/v1/gateway/keys");
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `获取网关 Key 列表失败: HTTP ${res.status}`);
  }
  return data;
}

export async function createGatewayKey(params: {
  name: string;
  group_id: string;
  rpm?: number;
  max_concurrent?: number;
}): Promise<{ key: string; record: GatewayKey }> {
  const res = await adminFetch("/admin/api/v1/gateway/keys", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(params),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `创建网关 Key 失败: HTTP ${res.status}`);
  }
  return data;
}

export async function updateGatewayKey(
  id: string,
  params: {
    name?: string;
    group_id?: string;
    rpm?: number;
    max_concurrent?: number;
    enabled?: boolean;
  }
): Promise<GatewayKey> {
  const res = await adminFetch(`/admin/api/v1/gateway/keys/${encodeURIComponent(id)}`, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(params),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `更新网关 Key 失败: HTTP ${res.status}`);
  }
  return data;
}

export async function deleteGatewayKey(id: string): Promise<void> {
  const res = await adminFetch(`/admin/api/v1/gateway/keys/${encodeURIComponent(id)}`, {
    method: "DELETE",
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `删除网关 Key 失败: HTTP ${res.status}`);
  }
}

export async function revealGatewayKeySecret(id: string): Promise<string> {
  const res = await adminFetch(`/admin/api/v1/gateway/keys/${encodeURIComponent(id)}/secret`);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `获取 Key 明文失败: HTTP ${res.status}`);
  }
  return data?.key || "";
}

export interface DealItem {
  id: string;
  title: string;
  summary: string;
  url: string;
  source: string;
  category: string;
  author?: string;
  likes: number;
  replies: number;
  views: number;
  score: number;
  is_hot: boolean;
  tags?: string[];
  published_at: string;
  crawled_at: string;
}

export interface DealsStatus {
  total_count: number;
  hot_count: number;
  last_update_at: string;
  next_update_at: string;
  interval: string;
  is_running: boolean;
  sources: string[];
}

export async function fetchDeals(params?: {
  sort?: string;
  hot_only?: boolean;
  source?: string;
  category?: string;
  keyword?: string;
  limit?: number;
  offset?: number;
}): Promise<{ items: DealItem[]; total: number }> {
  const query = new URLSearchParams();
  if (params?.sort) query.set("sort", params.sort);
  if (params?.hot_only) query.set("hot_only", "true");
  if (params?.source) query.set("source", params.source);
  if (params?.category) query.set("category", params.category);
  if (params?.keyword) query.set("keyword", params.keyword);
  if (params?.limit) query.set("limit", String(params.limit));
  if (params?.offset) query.set("offset", String(params.offset));

  const qs = query.toString();
  const url = `/admin/api/v1/deals${qs ? `?${qs}` : ""}`;
  const res = await adminFetch(url);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `获取羊毛资讯失败: HTTP ${res.status}`);
  }
  return { items: data.items || [], total: data.total || 0 };
}

export async function postDealsChat(params: {
  messages: Array<{ role: "user" | "assistant"; content: string }>;
  web_search: boolean;
}): Promise<{ answer: string }> {
  const res = await adminFetch("/admin/api/v1/deals/chat", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(params),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `线报助手请求失败: HTTP ${res.status}`);
  }
  return { answer: data.answer || "" };
}

export async function refreshDeals(): Promise<{ message: string; updated: number; status: DealsStatus }> {
  const res = await adminFetch("/admin/api/v1/deals/refresh", {
    method: "POST",
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `刷新羊毛资讯失败: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchDealsStatus(): Promise<DealsStatus> {
  const res = await adminFetch("/admin/api/v1/deals/status");
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `获取羊毛调度状态失败: HTTP ${res.status}`);
  }
  return data;
}

// ─── 系统配置中心 (System Config Center, ADR-0019) ───────────────────────

export interface SystemSettingItem {
  key: string;
  label: string;
  description: string;
  group_title: string;
  placeholder?: string;
  category: "multimodal" | "proxy" | "pool" | "gateway" | "storage" | "bootstrap" | string;
  type: "string" | "int" | "float" | "bool" | "duration" | string;
  default_value: string;
  is_secret: boolean;
  is_featured: boolean;
  profile_overridable: boolean;
  read_only: boolean;
  hot_reloadable: boolean;
  requires_restart: boolean;
  effective_value: string;
  scope_value: string;
  global_value: string;
  source: "profile" | "global" | "env" | "default" | string;
  has_scope_override: boolean;
  has_global_value: boolean;
  is_configured: boolean;
  updated_at?: string;
  updated_by?: string;
}

export interface SystemSettingsResponse {
  scope: string;
  active_profile: string;
  available_scopes: string[];
  items: SystemSettingItem[];
  bootstrap_env_template: string;
  requires_restart_keys?: string[];
}

export async function fetchSystemSettings(scope = "global"): Promise<SystemSettingsResponse> {
  const params = new URLSearchParams();
  if (scope) params.set("scope", scope);
  const res = await adminFetch(`/admin/api/v1/settings?${params.toString()}`);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `加载系统配置失败: HTTP ${res.status}`);
  }
  return data;
}

export async function updateSystemSettings(payload: {
  scope: string;
  values?: Record<string, string>;
  dotenv?: string;
}): Promise<SystemSettingsResponse> {
  const res = await adminFetch("/admin/api/v1/settings", {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `保存系统配置失败: HTTP ${res.status}`);
  }
  return data;
}

export async function deleteSystemSettingOverride(
  scope: string,
  key: string
): Promise<SystemSettingsResponse> {
  const params = new URLSearchParams({ scope, key });
  const res = await adminFetch(`/admin/api/v1/settings?${params.toString()}`, {
    method: "DELETE",
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `恢复默认配置失败: HTTP ${res.status}`);
  }
  return data;
}

export async function revealSystemSetting(
  scope: string,
  key: string
): Promise<{ key: string; scope: string; value: string; found: boolean }> {
  const res = await adminFetch("/admin/api/v1/settings/reveal", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ scope, key }),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `读取明文失败: HTTP ${res.status}`);
  }
  return data;
}

export async function exportSystemSettings(params: {
  scope: string;
  format: "dotenv" | "json";
  includeSecrets?: boolean;
}): Promise<{ scope: string; format: string; content: string }> {
  const qs = new URLSearchParams({
    scope: params.scope,
    format: params.format,
    include_secrets: params.includeSecrets ? "true" : "false",
  });
  const res = await adminFetch(`/admin/api/v1/settings/export?${qs.toString()}`);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `导出配置失败: HTTP ${res.status}`);
  }
  return data;
}

// ─── Meta Muse Chat 交互与历史消息调整 API ───────────────────────────────────

export interface MuseChatSession {
  session_id: string;
  title: string;
  snippet?: string;
  is_primary: boolean;
  is_thread: boolean;
  archived?: boolean;
  status?: string;
  can_send_messages: boolean;
  unread_count?: number;
  created_at_ms?: number;
  updated_at_ms?: number;
}

export interface MuseChatVideo {
  label?: string;
  path?: string;
  original_url?: string;
  byte_len?: number;
  local_url?: string;
  source?: "local" | "qiniu" | "muse" | string;
  storage_url?: string;
  task_id?: string;
}

export interface MuseChatMessage {
  message_id: string;
  seq: number;
  session_id?: string;
  event_name?: string;
  role: "user" | "assistant" | "system" | string;
  text: string;
  status?: string;
  reply_to_message_id?: string;
  created_at_ms?: number;
  videos?: MuseChatVideo[];
}

export interface MuseChatHistoryResponse {
  provider: string;
  account_id: string;
  account_email?: string;
  session_id?: string;
  limit: number;
  has_more: boolean;
  next_cursor?: number;
  sessions?: MuseChatSession[];
  messages: MuseChatMessage[];
}

export interface MuseSessionBinding {
  id: string;
  scope_type: "drama_episode" | "studio_batch" | "studio_task" | string;
  scope_key: string;
  series_id?: string;
  project_id?: string;
  episode_id?: string;
  shot_id?: string;
  batch_id?: string;
  root_task_id?: string;
  role: "master" | "sidechat" | string;
  protocol_mode: "native_sidechat" | "degraded_thread" | "legacy_primary" | string;
  status: "active" | "archiving" | "archived" | "rolled_over" | "failed" | string;
  account_id: string;
  account_email?: string;
  upstream_session_id: string;
  title?: string;
  workspace_dir: string;
  manifest_version: number;
  master_binding_id?: string;
  root_binding_id?: string;
  prev_binding_id?: string;
  next_binding_id?: string;
  generation: number;
  message_count: number;
  shot_count: number;
  last_seq: number;
  confirmed_task_id?: string;
  confirmed_path?: string;
  archive_reason?: string;
  meta_json?: string;
  last_activity_at?: string;
  archived_at?: string;
  created_at: string;
  updated_at: string;
}

export interface MuseRolloverConfig {
  max_messages: number;
  max_seq: number;
  max_shots: number;
  max_age_days: number;
  sidechat_max_turns_hint: number;
  sidechat_max_messages_hint: number;
}

export interface MuseBindingsResponse {
  ok: boolean;
  provider: string;
  account_id: string;
  scope_key?: string;
  workspace_dir?: string;
  master?: MuseSessionBinding | null;
  rollover_chain: MuseSessionBinding[];
  sidechats: MuseSessionBinding[];
  protocol_mode: string;
  protocol_level: string;
  manifest_version: number;
  rollover_config: MuseRolloverConfig;
}

export interface MuseCreateSideChatPayload {
  scope_type?: "drama_episode" | "studio_batch" | "studio_task" | string;
  scope_key?: string;
  series_id?: string;
  project_id?: string;
  project_title?: string;
  episode_id?: string;
  episode_number?: number;
  shot_id?: string;
  batch_id?: string;
  root_task_id?: string;
  parent_task_id?: string;
  title?: string;
  workspace_dir?: string;
  workspace_refs?: string[];
  required_vault_asset_ids?: string[];
  seed_video_path?: string;
  force_new?: boolean;
}

export interface MuseCreateSideChatResponse {
  ok: boolean;
  provider: string;
  account_id: string;
  binding: MuseSessionBinding;
  master?: MuseSessionBinding | null;
  session: MuseChatSession;
  protocol_mode: string;
  protocol_level: string;
  manifest_path?: string;
  manifest_version: number;
  seed_workspace_refs?: string[];
  synced_files?: string[];
  suggest_fresh_sidechat?: boolean;
  reused_existing?: boolean;
}

export interface MuseArchiveBindingResponse {
  ok: boolean;
  provider: string;
  account_id: string;
  binding: MuseSessionBinding;
  upstream_archived: boolean;
}

export interface MuseRolloverBindingResponse {
  ok: boolean;
  provider: string;
  account_id: string;
  old_binding: MuseSessionBinding;
  new_binding: MuseSessionBinding;
  reason: string;
  manifest_version: number;
}

export interface MuseWorkspaceFile {
  path: string;
  sandbox_uri: string;
  name: string;
  group: "manifest" | "refs" | "shots" | "takes" | "finals" | "other" | string;
  is_dir?: boolean;
  size?: number;
  mod_time_ms?: number;
  synced: boolean;
  vault_asset_id?: string;
  local_url?: string;
  source?: "noise_fs" | "sync_cache" | "manifest_db" | "chat_history" | string;
}

export interface MuseWorkspaceFilesResponse {
  ok: boolean;
  provider: string;
  account_id: string;
  workspace_dir: string;
  sandbox_dir: string;
  source: "noise_fs" | "virtual_cache" | string;
  protocol_level: string;
  manifest_version: number;
  files: MuseWorkspaceFile[];
}

export interface MuseFallbackUpload {
  workspace_path: string;
  sandbox_uri: string;
  vault_asset_id?: string;
  content_hash?: string;
  mime_type?: string;
  size?: number;
  local_temp_path?: string;
  fallback_note?: string;
}

export interface MuseWorkspaceSyncPayload {
  scope_type?: string;
  scope_key?: string;
  series_id?: string;
  project_id?: string;
  project_title?: string;
  episode_id?: string;
  episode_number?: number;
  batch_id?: string;
  root_task_id?: string;
  workspace_dir?: string;
  collection_id?: string;
  vault_asset_ids?: string[];
  workspace_refs?: string[];
  include_manifest?: boolean;
  verify_upstream?: boolean;
}

export interface MuseWorkspaceSyncResponse {
  ok: boolean;
  provider: string;
  account_id: string;
  scope_key: string;
  workspace_dir: string;
  manifest_path?: string;
  manifest_version?: number;
  synced: MuseWorkspaceFile[];
  skipped: MuseWorkspaceFile[];
  fallback_uploads: MuseFallbackUpload[];
  resolved_refs: string[];
  errors?: string[];
}

export interface MuseChatSendTask {
  task_id: string;
  account_id: string;
  session_id?: string;
  binding_id?: string;
  protocol_mode?: string;
  workspace_dir?: string;
  suggest_fresh_sidechat?: boolean;
  prompt: string;
  status: "PENDING" | "RUNNING" | "SUCCEEDED" | "FAILED";
  progress: number;
  stage_label?: string;
  new_messages?: MuseChatMessage[];
  videos?: MuseChatVideo[];
  error?: string;
  created_at: string;
  updated_at: string;
  completed_at?: string;
}

export interface MuseChatConfirmResponse {
  provider: string;
  registered_task_id?: string;
  registered_task?: VideoTask;
  result: {
    ok: boolean;
    account_id: string;
    account_email?: string;
    session_id?: string;
    message_id?: string;
    video?: MuseChatVideo;
    session_closed: boolean;
    binding?: MuseSessionBinding | null;
    archived_sidechat?: boolean;
    final_workspace_path?: string;
    manifest_version?: number;
    master_rolled_over?: boolean;
    new_master_binding_id?: string;
    message: string;
  };
}

export interface MuseAnchorContextResponse {
  provider: string;
  account_id: string;
  account_email?: string;
  session_id?: string;
  anchor_found: boolean;
  match_method?: string;
  anchor_message_id?: string;
  anchor_seq?: number;
  anchor_video?: MuseChatVideo;
  before_count: number;
  after_limit: number;
  filtered_noise_count: number;
  has_more_before: boolean;
  has_more_after: boolean;
  sessions?: MuseChatSession[];
  messages: MuseChatMessage[];
}

export async function listMuseChatSessions(
  accountId: string,
  provider = "meta_muse"
): Promise<{ provider: string; account_id: string; sessions: MuseChatSession[] }> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/${encodeURIComponent(accountId)}/muse-chat/sessions`
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `获取 Muse 会话列表失败: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchMuseChatMessages(
  accountId: string,
  params?: {
    provider?: string;
    sessionId?: string;
    limit?: number;
    beforeSeq?: number;
    includeSessions?: boolean;
  }
): Promise<MuseChatHistoryResponse> {
  const provider = params?.provider || "meta_muse";
  const qs = new URLSearchParams();
  if (params?.limit && params.limit > 0) qs.set("limit", String(params.limit));
  if (params?.sessionId) qs.set("session_id", params.sessionId);
  if (params?.beforeSeq && params.beforeSeq > 0) qs.set("before_seq", String(params.beforeSeq));
  if (typeof params?.includeSessions === "boolean") {
    qs.set("include_sessions", params.includeSessions ? "true" : "false");
  }
  const query = qs.toString();
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/${encodeURIComponent(accountId)}/muse-chat/messages${query ? `?${query}` : ""}`
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `拉取 Muse 历史消息失败: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchMuseChatAnchorContext(
  accountId: string,
  params?: {
    provider?: string;
    videoTaskId?: string;
    sessionId?: string;
    vidId?: string;
    anchorMsgId?: string;
    anchorSeq?: number;
    anchorAssetPath?: string;
    anchorAssetUrl?: string;
    anchorPrompt?: string;
    createdAtMs?: number;
    beforeCount?: number;
    afterLimit?: number;
    includeSessions?: boolean;
  }
): Promise<MuseAnchorContextResponse> {
  const provider = params?.provider || "meta_muse";
  const qs = new URLSearchParams();
  if (params?.videoTaskId) qs.set("video_task_id", params.videoTaskId);
  if (params?.sessionId) qs.set("session_id", params.sessionId);
  if (params?.vidId) qs.set("vid_id", params.vidId);
  if (params?.anchorMsgId) qs.set("anchor_msg_id", params.anchorMsgId);
  if (params?.anchorSeq && params.anchorSeq > 0) qs.set("anchor_seq", String(params.anchorSeq));
  if (params?.anchorAssetPath) qs.set("anchor_asset_path", params.anchorAssetPath);
  if (params?.anchorAssetUrl) qs.set("anchor_asset_url", params.anchorAssetUrl);
  if (params?.anchorPrompt) qs.set("anchor_prompt", params.anchorPrompt);
  if (params?.createdAtMs && params.createdAtMs > 0) qs.set("created_at_ms", String(params.createdAtMs));
  if (params?.beforeCount && params.beforeCount > 0) qs.set("before_count", String(params.beforeCount));
  if (params?.afterLimit && params.afterLimit > 0) qs.set("after_limit", String(params.afterLimit));
  if (typeof params?.includeSessions === "boolean") {
    qs.set("include_sessions", params.includeSessions ? "true" : "false");
  }
  const query = qs.toString();
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/${encodeURIComponent(accountId)}/muse-chat/anchor-context${query ? `?${query}` : ""}`
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `拉取 Muse 锚点上下文失败: HTTP ${res.status}`);
  }
  return data;
}

export async function sendMuseChatMessage(
  accountId: string,
  payload: {
    session_id?: string;
    binding_id?: string;
    scope_key?: string;
    series_id?: string;
    project_id?: string;
    episode_id?: string;
    shot_id?: string;
    batch_id?: string;
    workspace_dir?: string;
    workspace_refs?: string[];
    required_vault_asset_ids?: string[];
    auto_create_sidechat?: boolean;
    prompt: string;
    duration?: number;
    aspect_ratio?: string;
    resolution?: string;
    image_url?: string;
    audio_url?: string;
    video_url?: string;
    anchor_video_path?: string;
    anchor_video_label?: string;
    anchor_message_id?: string;
    anchor_seq?: number;
    anchor_prompt?: string;
    anchor_vid_id?: string;
    parent_task_id?: string;
    cross_account_ref?: boolean;
  },
  provider = "meta_muse"
): Promise<{ provider: string; account_id: string; task: MuseChatSendTask }> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/${encodeURIComponent(accountId)}/muse-chat/send`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `发送 Muse Chat 消息失败: HTTP ${res.status}`);
  }
  return data;
}

export async function getMuseChatTask(
  accountId: string,
  taskId: string,
  provider = "meta_muse"
): Promise<{ provider: string; account_id: string; task: MuseChatSendTask }> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/${encodeURIComponent(accountId)}/muse-chat/tasks/${encodeURIComponent(taskId)}`
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `查询 Muse Chat 任务失败: HTTP ${res.status}`);
  }
  return data;
}

export async function materializeMuseChatVideo(
  accountId: string,
  video: MuseChatVideo,
  provider = "meta_muse",
  extra?: { messageId?: string; anchorTaskId?: string }
): Promise<{ ok: boolean; provider: string; account_id: string; video: MuseChatVideo }> {
  const payload = {
    ...video,
    ...(extra?.messageId ? { message_id: extra.messageId } : {}),
    ...(extra?.anchorTaskId ? { anchor_task_id: extra.anchorTaskId } : {}),
  };
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/${encodeURIComponent(accountId)}/muse-chat/video`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `加载 Muse 视频失败: HTTP ${res.status}`);
  }
  return data;
}

export async function confirmMuseChat(
  accountId: string,
  payload: {
    session_id?: string;
    binding_id?: string;
    scope_key?: string;
    series_id?: string;
    project_id?: string;
    episode_id?: string;
    shot_id?: string;
    batch_id?: string;
    message_id?: string;
    upstream_seq?: number;
    video_path?: string;
    original_url?: string;
    local_url?: string;
    label?: string;
    byte_len?: number;
    prompt?: string;
    parent_task_id?: string;
    root_task_id?: string;
    duration?: number;
    aspect_ratio?: string;
    resolution?: string;
    image_url?: string;
    audio_url?: string;
    close_session?: boolean;
    write_back_final?: boolean;
    archive_sidechat?: boolean;
    sync_to_drama?: boolean;
  },
  provider = "meta_muse"
): Promise<MuseChatConfirmResponse> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/${encodeURIComponent(accountId)}/muse-chat/confirm`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `确认 Muse Chat 结果失败: HTTP ${res.status}`);
  }
  return data;
}

export async function closeMuseChatSession(
  accountId: string,
  provider = "meta_muse"
): Promise<{ ok: boolean; message?: string }> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/${encodeURIComponent(accountId)}/muse-chat/close`,
    { method: "POST" }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `关闭 Muse Chat 会话失败: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchMuseChatBindings(
  accountId: string,
  params?: {
    provider?: string;
    scopeKey?: string;
    scopeType?: string;
    seriesId?: string;
    projectId?: string;
    episodeId?: string;
    shotId?: string;
    batchId?: string;
    rootTaskId?: string;
    role?: string;
    includeArchived?: boolean;
    limit?: number;
  }
): Promise<MuseBindingsResponse> {
  const provider = params?.provider || "meta_muse";
  const qs = new URLSearchParams();
  if (params?.scopeKey) qs.set("scope_key", params.scopeKey);
  if (params?.scopeType) qs.set("scope_type", params.scopeType);
  if (params?.seriesId) qs.set("series_id", params.seriesId);
  if (params?.projectId) qs.set("project_id", params.projectId);
  if (params?.episodeId) qs.set("episode_id", params.episodeId);
  if (params?.shotId) qs.set("shot_id", params.shotId);
  if (params?.batchId) qs.set("batch_id", params.batchId);
  if (params?.rootTaskId) qs.set("root_task_id", params.rootTaskId);
  if (params?.role) qs.set("role", params.role);
  if (typeof params?.includeArchived === "boolean") {
    qs.set("include_archived", params.includeArchived ? "true" : "false");
  }
  if (params?.limit && params.limit > 0) qs.set("limit", String(params.limit));
  const query = qs.toString();
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/${encodeURIComponent(accountId)}/muse-chat/bindings${query ? `?${query}` : ""}`
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `获取 Muse 会话绑定失败: HTTP ${res.status}`);
  }
  return data;
}

export async function createMuseSideChat(
  accountId: string,
  payload: MuseCreateSideChatPayload,
  provider = "meta_muse"
): Promise<MuseCreateSideChatResponse> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/${encodeURIComponent(accountId)}/muse-chat/sidechats`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `创建 Muse 干净旁聊失败: HTTP ${res.status}`);
  }
  return data;
}

export async function archiveMuseBinding(
  accountId: string,
  bindingId: string,
  reason = "manual",
  provider = "meta_muse"
): Promise<MuseArchiveBindingResponse> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/${encodeURIComponent(accountId)}/muse-chat/bindings/${encodeURIComponent(bindingId)}/archive`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ reason }),
    }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `归档 Muse 会话失败: HTTP ${res.status}`);
  }
  return data;
}

export async function rolloverMuseBinding(
  accountId: string,
  bindingId: string,
  reason = "manual",
  provider = "meta_muse"
): Promise<MuseRolloverBindingResponse> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/${encodeURIComponent(accountId)}/muse-chat/bindings/${encodeURIComponent(bindingId)}/rollover`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ reason }),
    }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `滚动 Muse 主聊失败: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchMuseWorkspaceFiles(
  accountId: string,
  params?: {
    provider?: string;
    scopeKey?: string;
    workspaceDir?: string;
  }
): Promise<MuseWorkspaceFilesResponse> {
  const provider = params?.provider || "meta_muse";
  const qs = new URLSearchParams();
  if (params?.scopeKey) qs.set("scope_key", params.scopeKey);
  if (params?.workspaceDir) qs.set("workspace_dir", params.workspaceDir);
  const query = qs.toString();
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/${encodeURIComponent(accountId)}/muse-chat/workspace/files${query ? `?${query}` : ""}`
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `获取 Muse Workspace 文件失败: HTTP ${res.status}`);
  }
  return data;
}

export async function syncMuseWorkspaceAssets(
  accountId: string,
  payload: MuseWorkspaceSyncPayload,
  provider = "meta_muse"
): Promise<MuseWorkspaceSyncResponse> {
  const res = await adminFetch(
    `/admin/api/v1/providers/${encodeURIComponent(provider)}/accounts/${encodeURIComponent(accountId)}/muse-chat/workspace/sync`,
    {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    }
  );
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error?.message || `同步 Muse Workspace 素材失败: HTTP ${res.status}`);
  }
  return data;
}

// ─── 统一用户收藏与创意资产库 (#/assets) & MCP 工具桥 ─────────────────────────────

export type UserAssetType =
  | "prompt"
  | "image"
  | "video"
  | "audio"
  | "character"
  | "scene"
  | "prop"
  | "text"
  | "file";

export interface AssetCollection {
  id: string;
  name: string;
  description?: string;
  color?: string;
  icon?: string;
  sort_order?: number;
  asset_count?: number;
  created_at: string;
  updated_at: string;
}

export interface AssetAttachmentSummary {
  id: string;
  type: UserAssetType;
  sub_type?: string;
  title: string;
  url?: string;
  thumb_url?: string;
  mime_type?: string;
  file_size?: number;
  is_cover?: boolean;
}

export interface AssetParentSummary {
  id: string;
  type: UserAssetType;
  sub_type?: string;
  title: string;
  content?: string;
  content_zh?: string;
  negative_prompt?: string;
  variables_json?: string;
  meta_json?: string;
  cover_url?: string;
}

export interface UserAsset {
  id: string;
  type: UserAssetType;
  sub_type?: string;
  title: string;
  description?: string;
  content?: string;
  content_zh?: string;
  negative_prompt?: string;
  variables_json?: string;
  meta_json?: string;
  collection_id?: string;
  parent_asset_id?: string;
  group_id?: string;
  cover_url?: string;
  tags?: string[];
  is_pinned: boolean;
  is_favorite: boolean;
  source: string;
  source_ref_id?: string;
  source_url?: string;
  storage_type?: string;
  file_path?: string;
  url?: string;
  thumb_url?: string;
  file_size: number;
  mime_type?: string;
  content_hash?: string;
  use_count: number;
  last_used_at?: string;
  created_at: string;
  updated_at: string;
  attachment_count?: number;
  attachments?: AssetAttachmentSummary[];
  parent_asset?: AssetParentSummary;
}

export interface UserAssetListResponse {
  items: UserAsset[];
  total: number;
  page: number;
  page_size: number;
  type_counts: Record<string, number>;
  collections: AssetCollection[];
}

export interface CreateUserAssetInput {
  id?: string;
  type: UserAssetType;
  sub_type?: string;
  title: string;
  description?: string;
  content?: string;
  content_zh?: string;
  negative_prompt?: string;
  variables_json?: string;
  meta_json?: string;
  collection_id?: string;
  parent_asset_id?: string;
  group_id?: string;
  cover_url?: string;
  tags?: string[];
  is_pinned?: boolean;
  is_favorite?: boolean;
  source?: string;
  source_ref_id?: string;
  source_url?: string;
  url?: string;
  b64_json?: string;
  mime_type?: string;
}

export interface UpdateUserAssetInput {
  type?: UserAssetType;
  sub_type?: string;
  title?: string;
  description?: string;
  content?: string;
  content_zh?: string;
  negative_prompt?: string;
  variables_json?: string;
  meta_json?: string;
  collection_id?: string;
  parent_asset_id?: string;
  group_id?: string;
  cover_url?: string;
  tags?: string[];
  is_pinned?: boolean;
  is_favorite?: boolean;
}

export interface AssetAIModelInfo {
  id: string;
  provider: string;
  label: string;
  supports_vision: boolean;
  supports_reasoning: boolean;
  available: boolean;
  recommended?: boolean;
}

export interface AssetAIModelsResponse {
  models: AssetAIModelInfo[];
  default_vision_model?: string;
  default_text_model?: string;
}

export interface AssetAIDraft {
  type: UserAssetType;
  sub_type?: string;
  title: string;
  description?: string;
  content?: string;
  content_zh?: string;
  negative_prompt?: string;
  tags?: string[];
  variables?: PromptVariable[];
  meta?: Record<string, unknown>;
}

export interface ExtractURLCandidateImage {
  url: string;
  alt?: string;
  source?: string;
  width?: number;
  height?: number;
}

export interface AIParseAssetResponse {
  draft: AssetAIDraft;
  candidate_images?: ExtractURLCandidateImage[];
  used_model?: string;
  used_fallback?: boolean;
  warning?: string;
}

export interface ExtractURLResponse {
  url: string;
  final_url: string;
  layer: "direct_media" | "static_html" | "browser_spa";
  browser_used: boolean;
  mime_type?: string;
  title?: string;
  description?: string;
  raw_text?: string;
  candidate_images?: ExtractURLCandidateImage[];
  draft: AssetAIDraft;
  used_model?: string;
  used_fallback?: boolean;
  warnings?: string[];
}

export interface ReversePromptResponse {
  reasoning?: string;
  title: string;
  prompt_en: string;
  prompt_zh: string;
  negative_prompt?: string;
  tags?: string[];
  variables?: PromptVariable[];
  recommended_model?: string;
  recommended_size?: string;
  style_notes?: string;
  used_model?: string;
  used_provider?: string;
}

export interface BundleAttachmentInput {
  asset_id?: string;
  type?: UserAssetType;
  sub_type?: string;
  title?: string;
  content?: string;
  url?: string;
  remote_url?: string;
  b64_json?: string;
  data_url?: string;
  mime_type?: string;
  tags?: string[];
  is_cover?: boolean;
}

export interface CreateAssetBundleInput {
  primary: CreateUserAssetInput;
  attachments: BundleAttachmentInput[];
  cover_url?: string;
}

export interface CreateAssetBundleResponse {
  asset: UserAsset;
  attachments?: UserAsset[];
  primary_deduplicated?: boolean;
  created_attachments: number;
  deduplicated_attachments: number;
  failed_attachments: number;
  warnings?: string[];
}

export interface SyncExistingAssetsResponse {
  created: number;
  skipped: number;
  scanned: number;
  by_source?: Record<string, number>;
}

export interface ImportUserAssetsResponse {
  imported: number;
  deduplicated: number;
  failed: number;
  total: number;
}

export async function fetchAssetCollections(): Promise<AssetCollection[]> {
  const res = await adminFetch("/admin/api/v1/asset-collections");
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `加载合集列表失败: HTTP ${res.status}`);
  }
  return data.collections || [];
}

export async function createAssetCollection(payload: {
  name: string;
  description?: string;
  color?: string;
  icon?: string;
  sort_order?: number;
}): Promise<AssetCollection> {
  const res = await adminFetch("/admin/api/v1/asset-collections", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `创建合集失败: HTTP ${res.status}`);
  }
  return data;
}

export async function updateAssetCollection(
  id: string,
  payload: {
    name?: string;
    description?: string;
    color?: string;
    icon?: string;
    sort_order?: number;
  }
): Promise<AssetCollection> {
  const res = await adminFetch(`/admin/api/v1/asset-collections/${encodeURIComponent(id)}`, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `更新合集失败: HTTP ${res.status}`);
  }
  return data;
}

export async function deleteAssetCollection(id: string): Promise<void> {
  const res = await adminFetch(`/admin/api/v1/asset-collections/${encodeURIComponent(id)}`, {
    method: "DELETE",
  });
  if (!res.ok) {
    const data = await res.json().catch(() => ({}));
    throw new Error(data?.error || `删除合集失败: HTTP ${res.status}`);
  }
}

export async function fetchUserAssets(params?: {
  type?: string;
  sub_type?: string;
  collection_id?: string;
  parent_asset_id?: string;
  group_id?: string;
  source?: string;
  tag?: string;
  pinned?: boolean;
  favorite?: boolean;
  q?: string;
  page?: number;
  pageSize?: number;
}): Promise<UserAssetListResponse> {
  const qs = new URLSearchParams();
  if (params?.type && params.type !== "all") qs.set("type", params.type);
  if (params?.sub_type && params.sub_type !== "all") qs.set("sub_type", params.sub_type);
  if (params?.collection_id && params.collection_id !== "all") qs.set("collection_id", params.collection_id);
  if (params?.parent_asset_id) qs.set("parent_asset_id", params.parent_asset_id);
  if (params?.group_id) qs.set("group_id", params.group_id);
  if (params?.source && params.source !== "all") qs.set("source", params.source);
  if (params?.tag) qs.set("tag", params.tag);
  if (params?.pinned) qs.set("pinned", "true");
  if (params?.favorite) qs.set("favorite", "true");
  if (params?.q) qs.set("q", params.q);
  if (params?.page) qs.set("page", String(params.page));
  if (params?.pageSize) qs.set("page_size", String(params.pageSize));
  const res = await adminFetch(`/admin/api/v1/assets?${qs.toString()}`);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `加载资产库失败: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchUserAssetById(id: string): Promise<UserAsset> {
  const res = await adminFetch(`/admin/api/v1/assets/${encodeURIComponent(id)}`);
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `加载资产详情失败: HTTP ${res.status}`);
  }
  return data;
}

export async function createUserAsset(
  payload: CreateUserAssetInput
): Promise<{ asset: UserAsset; deduplicated: boolean }> {
  const res = await adminFetch("/admin/api/v1/assets", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `保存资产失败: HTTP ${res.status}`);
  }
  return data;
}

export async function updateUserAsset(
  id: string,
  payload: UpdateUserAssetInput
): Promise<UserAsset> {
  const res = await adminFetch(`/admin/api/v1/assets/${encodeURIComponent(id)}`, {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `更新资产失败: HTTP ${res.status}`);
  }
  return data;
}

export async function deleteUserAsset(
  id: string,
  options?: { deleteChildren?: boolean }
): Promise<{ success: boolean; unlinked_count?: number; deleted_children?: number }> {
  const qs = options?.deleteChildren ? "?delete_children=true" : "";
  const res = await adminFetch(`/admin/api/v1/assets/${encodeURIComponent(id)}${qs}`, {
    method: "DELETE",
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data?.error || `删除资产失败: HTTP ${res.status}`);
  }
  return data;
}

export async function recordUserAssetUse(id: string): Promise<UserAsset> {
  const res = await adminFetch(`/admin/api/v1/assets/${encodeURIComponent(id)}/use`, {
    method: "POST",
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `记录使用失败: HTTP ${res.status}`);
  }
  return data;
}

export async function uploadUserAsset(payload: {
  file: File;
  type?: UserAssetType;
  sub_type?: string;
  title?: string;
  description?: string;
  content?: string;
  content_zh?: string;
  collection_id?: string;
  parent_asset_id?: string;
  group_id?: string;
  tags?: string[];
  is_pinned?: boolean;
  source?: string;
}): Promise<{ asset: UserAsset; deduplicated: boolean }> {
  const fd = new FormData();
  fd.append("file", payload.file);
  if (payload.type) fd.append("type", payload.type);
  if (payload.sub_type) fd.append("sub_type", payload.sub_type);
  if (payload.title) fd.append("title", payload.title);
  if (payload.description) fd.append("description", payload.description);
  if (payload.content) fd.append("content", payload.content);
  if (payload.content_zh) fd.append("content_zh", payload.content_zh);
  if (payload.collection_id) fd.append("collection_id", payload.collection_id);
  if (payload.parent_asset_id) fd.append("parent_asset_id", payload.parent_asset_id);
  if (payload.group_id) fd.append("group_id", payload.group_id);
  if (payload.tags && payload.tags.length > 0) fd.append("tags", JSON.stringify(payload.tags));
  if (payload.is_pinned) fd.append("is_pinned", "true");
  if (payload.source) fd.append("source", payload.source);

  const res = await adminFetch("/admin/api/v1/assets/upload", {
    method: "POST",
    body: fd,
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `上传资产失败: HTTP ${res.status}`);
  }
  return data;
}

export async function createUserAssetBundle(
  payload: CreateAssetBundleInput
): Promise<CreateAssetBundleResponse> {
  const res = await adminFetch("/admin/api/v1/assets/bundle", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `创建复合资产失败: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchAssetAIModels(): Promise<AssetAIModelsResponse> {
  const res = await adminFetch("/admin/api/v1/assets/ai-models");
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `获取 AI 模型列表失败: HTTP ${res.status}`);
  }
  return data;
}

export async function aiParseAsset(payload: {
  raw_text?: string;
  raw_html?: string;
  source_url?: string;
  images?: string[];
  model?: string;
  hint_type?: string;
}): Promise<AIParseAssetResponse> {
  const res = await adminFetch("/admin/api/v1/assets/ai-parse", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `AI 解析失败: HTTP ${res.status}`);
  }
  return data;
}

export async function extractURLForAsset(payload: {
  url: string;
  use_browser_fallback?: boolean;
  ai_parse?: boolean;
  model?: string;
}): Promise<ExtractURLResponse> {
  const res = await adminFetch("/admin/api/v1/assets/extract-url", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `URL 智能提取失败: HTTP ${res.status}`);
  }
  return data;
}

export async function reversePromptFromImage(payload: {
  file?: File;
  image_data_url?: string;
  b64_json?: string;
  image_url?: string;
  asset_id?: string;
  model?: string;
  focus?: string;
  extra_hint?: string;
}): Promise<ReversePromptResponse> {
  let res: Response;
  if (payload.file) {
    const fd = new FormData();
    fd.append("file", payload.file);
    if (payload.model) fd.append("model", payload.model);
    if (payload.focus) fd.append("focus", payload.focus);
    if (payload.extra_hint) fd.append("extra_hint", payload.extra_hint);
    res = await adminFetch("/admin/api/v1/assets/reverse-prompt", {
      method: "POST",
      body: fd,
    });
  } else {
    res = await adminFetch("/admin/api/v1/assets/reverse-prompt", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload),
    });
  }
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `AI 看图反推失败: HTTP ${res.status}`);
  }
  return data;
}

export async function fetchURLToUserAsset(payload: {
  url: string;
  type?: string;
  sub_type?: string;
  title?: string;
  description?: string;
  collection_id?: string;
  tags?: string[];
  is_pinned?: boolean;
}): Promise<{ asset: UserAsset; deduplicated: boolean }> {
  const res = await adminFetch("/admin/api/v1/assets/fetch-url", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `URL 抓存失败: HTTP ${res.status}`);
  }
  return data;
}

export async function syncExistingToAssetVault(payload?: {
  sources?: string[];
  gallery_favorites_only?: boolean;
  collection_id?: string;
}): Promise<SyncExistingAssetsResponse> {
  const res = await adminFetch("/admin/api/v1/assets/sync-existing", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload || {}),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `同步既有资产失败: HTTP ${res.status}`);
  }
  return data;
}

export async function exportUserAssets(params: {
  format: "json" | "markdown";
  collection_id?: string;
  type?: string;
}): Promise<string> {
  const qs = new URLSearchParams({ format: params.format });
  if (params.collection_id && params.collection_id !== "all") {
    qs.set("collection_id", params.collection_id);
  }
  if (params.type && params.type !== "all") {
    qs.set("type", params.type);
  }
  const res = await adminFetch(`/admin/api/v1/assets/export?${qs.toString()}`);
  const text = await res.text();
  if (!res.ok) {
    throw new Error(`导出资产失败: HTTP ${res.status}`);
  }
  return text;
}

export async function importUserAssets(payload: {
  format?: "json" | "markdown";
  markdown?: string;
  collections?: Partial<AssetCollection>[];
  assets?: CreateUserAssetInput[];
}): Promise<ImportUserAssetsResponse> {
  const res = await adminFetch("/admin/api/v1/assets/import", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `导入资产失败: HTTP ${res.status}`);
  }
  return data;
}

export async function executeMCPTool<T = unknown>(
  name: string,
  args: Record<string, unknown>,
  scope: "ops" | "studio" | "drama" | "all" = "studio",
  mode: "readonly" | "full" = "full"
): Promise<T> {
  const res = await adminFetch("/admin/api/v1/mcp/execute", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      name,
      arguments: args,
      scope,
      mode,
    }),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(data?.error || `MCP 工具 ${name} 执行失败: HTTP ${res.status}`);
  }
  return data.result as T;
}

export type StudioVoiceKind = "clone" | "design";
export interface StudioVoiceChannel {
  provider: string;
  label: string;
  available: boolean;
  clone_models: string[];
  design_models: string[];
}
export interface StudioVoice {
  voice_id: string;
  provider: string;
  model: string;
  kind: StudioVoiceKind;
  name: string;
  status: "creating" | "ready" | "failed" | "unknown";
  status_reason?: string;
  request_id?: string;
  has_preview: boolean;
}
const studioVoicesPath = "/admin/api/v1/audio/custom-voices";
async function studioVoiceResponse(res: Response) {
  if (!res.ok) {
    const data = await res.json().catch(() => null);
    const error = data?.error;
    const message = typeof error === "string" ? error : error?.message;
    throw new Error(message || `音色操作失败（HTTP ${res.status}）`);
  }
  return res;
}
export async function fetchStudioVoiceChannels(): Promise<StudioVoiceChannel[]> {
  return (await (await studioVoiceResponse(await adminFetch(studioVoicesPath + "/capabilities"))).json()).channels;
}
export async function fetchStudioVoices(): Promise<StudioVoice[]> {
  return (await (await studioVoiceResponse(await adminFetch(studioVoicesPath))).json()).voices;
}
export async function createStudioVoice(data: FormData | Record<string, string>, key: string): Promise<StudioVoice> {
  const headers = new Headers({ "Idempotency-Key": key });
  if (!(data instanceof FormData)) headers.set("Content-Type", "application/json");
  return (await studioVoiceResponse(await adminFetch(studioVoicesPath, {
    method: "POST", headers, body: data instanceof FormData ? data : JSON.stringify(data),
  }))).json();
}
export async function refreshStudioVoice(id: string): Promise<StudioVoice> {
  return (await studioVoiceResponse(await adminFetch(studioVoicesPath + "/" + encodeURIComponent(id) + "/refresh", { method: "POST" }))).json();
}
export async function fetchStudioVoicePreview(id: string, signal?: AbortSignal) {
  const res = await studioVoiceResponse(await adminFetch(studioVoicesPath + "/" + encodeURIComponent(id) + "/preview", { method: "POST", signal }));
  return { blob: await res.blob(), cacheStatus: "hit", provider: "", voice: id };
}
