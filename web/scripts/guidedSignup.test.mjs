import assert from "node:assert/strict";
import test from "node:test";
import {
  deriveGuidedSignupSteps,
  formatGuidedSignupCountdown,
  generateSignupPassword,
  isGuidedSignupTaskActive,
  validateGuidedSignupInput,
} from "../src/lib/guidedSignup.ts";

// 确定性随机源：按 0..255 循环取值，便于复现每个位置上的字节。
function cyclingRandomBytes(count) {
  return Uint8Array.from({ length: count }, (_, index) => index % 251);
}

function stateMap(steps) {
  return Object.fromEntries(steps.map((step) => [step.key, step.state]));
}

function makeTask(overrides = {}) {
  return {
    id: "task-1",
    provider: "grok",
    email: "demo@example.com",
    status: "running",
    phase: "open_signup",
    phase_label: "打开官方注册页",
    email_prefilled: false,
    browser_closed: false,
    proxy_mode: "direct",
    phases: [{ phase: "open_signup", label: "打开官方注册页", at: "2026-12-13T10:00:00+08:00" }],
    timeout_seconds: 600,
    created_at: "2026-12-13T10:00:00+08:00",
    updated_at: "2026-12-13T10:00:00+08:00",
    ...overrides,
  };
}

test("generated signup password is long, readable and passes the shared validation", () => {
  const password = generateSignupPassword(20, cyclingRandomBytes);
  assert.equal(password.length, 20);
  assert.match(password, /^[a-z]/);
  assert.match(password, /[A-Z]/);
  assert.match(password, /[2-9]/);
  // 去掉容易看错的 0/O/1/l/I，也不含会破坏卡密行格式的字符。
  assert.doesNotMatch(password, /[0O1lI|\s]/);
  assert.equal(validateGuidedSignupInput({ email: "demo@example.com", password }), null);
  // 前三位不会固定为「小写、大写、数字」：洗牌打散了字符类别。
  const second = generateSignupPassword(20, (count) =>
    Uint8Array.from({ length: count }, (_, index) => (index * 7 + 3) % 251)
  );
  assert.notEqual(second, password);
  assert.equal(second.length, 20);
});

test("generated signup password never falls below a safe length", () => {
  assert.equal(generateSignupPassword(0, cyclingRandomBytes).length, 20);
  assert.equal(generateSignupPassword(4, cyclingRandomBytes).length, 12);
  assert.equal(generateSignupPassword(64, cyclingRandomBytes).length, 64);
});

test("signup input validation mirrors the backend rules", () => {
  const valid = { email: "demo@example.com", password: "Signup-Pass-123" };
  assert.equal(validateGuidedSignupInput(valid), null);
  assert.equal(validateGuidedSignupInput({ email: "  demo@example.com  ", password: "Signup-Pass-123" }), null);

  const cases = [
    [{ email: "", password: "Signup-Pass-123" }, "邮箱地址"],
    [{ email: "demo", password: "Signup-Pass-123" }, "邮箱格式无效"],
    [{ email: "demo@example", password: "Signup-Pass-123" }, "邮箱格式无效"],
    [{ email: "#demo@example.com", password: "Signup-Pass-123" }, "邮箱格式无效"],
    [{ email: "demo@example.com", password: "" }, "登录密码"],
    [{ email: "demo@example.com", password: "abc123" }, "8 到 128"],
    [{ email: "demo@example.com", password: "a".repeat(129) }, "8 到 128"],
    [{ email: "demo@example.com", password: "pass|word123" }, "密码不能包含"],
    [{ email: "demo@example.com", password: "password\n1234" }, "密码不能包含"],
    [{ email: "demo@example.com", password: " password123 " }, "首尾"],
    // 与后端一致：不换行空格、控制字符不能混进邮箱；C1 控制字符不能混进密码。
    [{ email: `demo${String.fromCharCode(0x00a0)}@example.com`, password: "Signup-Pass-123" }, "邮箱格式无效"],
    [{ email: `demo${String.fromCharCode(0x0001)}@example.com`, password: "Signup-Pass-123" }, "邮箱格式无效"],
    [{ email: "demo@example.com", password: `password${String.fromCharCode(0x0085)}1234` }, "密码不能包含"],
  ];
  for (const [input, expected] of cases) {
    const error = validateGuidedSignupInput(input);
    assert.ok(error && error.includes(expected), `${JSON.stringify(input)} -> ${error}`);
  }
});

test("an active signup task is running or cancelling", () => {
  assert.equal(isGuidedSignupTaskActive(null), false);
  assert.equal(isGuidedSignupTaskActive(makeTask({ status: "running" })), true);
  assert.equal(isGuidedSignupTaskActive(makeTask({ status: "cancelling" })), true);
  for (const status of ["completed", "failed", "cancelled"]) {
    assert.equal(isGuidedSignupTaskActive(makeTask({ status })), false);
  }
});

test("step list starts at opening the signup page when no task exists", () => {
  const steps = deriveGuidedSignupSteps(null);
  assert.deepEqual(steps.map((step) => step.key), [
    "open_signup",
    "prefill_email",
    "wait_human",
    "extract_credentials",
    "verify_pool",
    "result",
  ]);
  assert.deepEqual(stateMap(steps), {
    open_signup: "current",
    prefill_email: "pending",
    wait_human: "pending",
    extract_credentials: "pending",
    verify_pool: "pending",
    result: "pending",
  });
});

const WAIT_STARTED_AT = "2026-12-13T10:00:05+08:00";
const waitingTask = () =>
  makeTask({
    phase: "wait_human",
    phases: [
      { phase: "open_signup", label: "", at: "2026-12-13T10:00:00+08:00" },
      { phase: "wait_human", label: "", at: WAIT_STARTED_AT },
    ],
  });

test("a missing prefill is only flagged after the page had time to load", () => {
  // 刚进入「等待本人完成」：页面可能还在加载，预填会在几秒内发生，此时不提示。
  const early = deriveGuidedSignupSteps(waitingTask(), Date.parse(WAIT_STARTED_AT) + 3000);
  assert.equal(stateMap(early).prefill_email, "pending");

  // 超过宽限期仍未预填：提示本人点「使用邮箱注册」后手动输入邮箱。
  const late = deriveGuidedSignupSteps(waitingTask(), Date.parse(WAIT_STARTED_AT) + 20000);
  assert.deepEqual(stateMap(late), {
    open_signup: "done",
    prefill_email: "attention",
    wait_human: "current",
    extract_credentials: "pending",
    verify_pool: "pending",
    result: "pending",
  });
  assert.match(late.find((step) => step.key === "prefill_email").hint, /手动输入邮箱/);
});

test("a verified prefill milestone marks the email step done while still waiting", () => {
  const steps = deriveGuidedSignupSteps(
    makeTask({
      phase: "wait_human",
      email_prefilled: true,
      phases: [
        { phase: "open_signup", label: "", at: "" },
        { phase: "wait_human", label: "", at: "" },
        { phase: "prefill_email", label: "已预填邮箱", at: "" },
      ],
    })
  );
  assert.deepEqual(stateMap(steps), {
    open_signup: "done",
    prefill_email: "done",
    wait_human: "current",
    extract_credentials: "pending",
    verify_pool: "pending",
    result: "pending",
  });
});

test("extraction and verification advance the step list without regressing", () => {
  const phases = ["open_signup", "wait_human", "prefill_email", "extract_credentials", "verify_pool"].map(
    (phase) => ({ phase, label: "", at: "" })
  );
  const steps = deriveGuidedSignupSteps(makeTask({ phase: "verify_pool", email_prefilled: true, phases }));
  assert.deepEqual(stateMap(steps), {
    open_signup: "done",
    prefill_email: "done",
    wait_human: "done",
    extract_credentials: "done",
    verify_pool: "current",
    result: "pending",
  });
});

test("a completed task shows the account probe result", () => {
  const base = makeTask({
    status: "completed",
    phase: "signup_completed",
    email_prefilled: true,
    phases: ["open_signup", "wait_human", "prefill_email", "extract_credentials", "verify_pool"].map(
      (phase) => ({ phase, label: "", at: "" })
    ),
  });
  const passed = deriveGuidedSignupSteps({ ...base, account_id: "grok-demo", probe: { ok: true, latency_ms: 120, message: "" } });
  assert.equal(Object.values(stateMap(passed)).every((state) => state === "done"), true);
  assert.equal(passed.at(-1).label, "注册完成");
  assert.match(passed.at(-1).detail, /测活通过（120ms）/);

  const rejected = deriveGuidedSignupSteps({
    ...base,
    probe: { ok: false, status: "expired", message: "凭据已失效 HTTP 401" },
  });
  assert.match(rejected.at(-1).detail, /测活未通过：凭据已失效 HTTP 401/);
});

test("failures and cancellations mark the step that was in progress", () => {
  const failedEarly = deriveGuidedSignupSteps(
    makeTask({
      status: "failed",
      phase: "signup_failed",
      error: "等待本人完成注册超时（10 分钟），浏览器已关闭，未写入账号",
      phases: [
        { phase: "open_signup", label: "", at: "" },
        { phase: "wait_human", label: "", at: "" },
        { phase: "signup_failed", label: "", at: "" },
      ],
    })
  );
  assert.deepEqual(stateMap(failedEarly), {
    open_signup: "done",
    prefill_email: "attention",
    wait_human: "failed",
    extract_credentials: "pending",
    verify_pool: "pending",
    result: "failed",
  });
  assert.match(failedEarly.at(-1).detail, /超时/);

  const failedLate = deriveGuidedSignupSteps(
    makeTask({
      status: "failed",
      phase: "signup_failed",
      email_prefilled: true,
      error: "凭据写入号池失败",
      phases: [
        "open_signup",
        "wait_human",
        "prefill_email",
        "extract_credentials",
        "verify_pool",
      ].map((phase) => ({ phase, label: "", at: "" })),
    })
  );
  assert.deepEqual(stateMap(failedLate), {
    open_signup: "done",
    prefill_email: "done",
    wait_human: "done",
    extract_credentials: "done",
    verify_pool: "failed",
    result: "failed",
  });

  const cancelled = deriveGuidedSignupSteps(
    makeTask({
      status: "cancelled",
      phase: "signup_cancelled",
      browser_closed: true,
      phases: [{ phase: "open_signup", label: "", at: "" }],
    })
  );
  assert.equal(cancelled.find((step) => step.key === "open_signup").state, "cancelled");
  assert.equal(cancelled.at(-1).state, "cancelled");
  assert.equal(cancelled.at(-1).label, "已取消");
});

test("cancelling keeps the current step visible instead of jumping to a result", () => {
  const steps = deriveGuidedSignupSteps(makeTask({ status: "cancelling", phase: "wait_human" }));
  assert.equal(steps.find((step) => step.key === "wait_human").state, "current");
  assert.equal(steps.at(-1).state, "pending");
});

test("countdown formats the remaining time until the task deadline", () => {
  const nowMs = Date.parse("2026-12-13T10:00:00+08:00");
  assert.equal(formatGuidedSignupCountdown(undefined, nowMs), "");
  assert.equal(formatGuidedSignupCountdown("2026-12-13T10:01:35+08:00", nowMs), "01:35");
  assert.equal(formatGuidedSignupCountdown("2026-12-13T10:10:00+08:00", nowMs), "10:00");
  assert.equal(formatGuidedSignupCountdown("2026-12-13T09:59:00+08:00", nowMs), "00:00");
});
