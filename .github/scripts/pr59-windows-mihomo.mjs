import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { mkdir, mkdtemp, readFile, rename, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:net';
import { join } from 'node:path';
import { setTimeout as sleep } from 'node:timers/promises';
import { pathToFileURL } from 'node:url';

assert.equal(process.platform, 'win32');
assert.equal(process.env.RUNNER_ENVIRONMENT, 'github-hosted');
assert.equal(execFileSync('git', ['rev-parse', 'HEAD'], { encoding: 'utf8' }).trim(), process.env.PR_HEAD);
console.log(`PR head: ${process.env.PR_HEAD}`);

const temp = await mkdtemp(join(process.env.RUNNER_TEMP, 'pr59-mihomo-'));
const deployment = join(temp, 'Clash Verge', 'resources');
const exe = join(deployment, 'mihomo.exe');
const appExe = join(temp, 'acceptance-app.exe');
const config = join(temp, 'mihomo.yaml');
const version = 'v1.19.19';
const hash = '7f48c95a080a3aa4d2b7617510c550188113afd7607b3b0ab1038e1d2aea6782';
const ps = (code) => execFileSync('powershell.exe', ['-NoProfile', '-NonInteractive', '-Command', code], { encoding: 'utf8', timeout: 20_000 }).trim();
const mihomo = () => JSON.parse(ps(`$p = Get-CimInstance Win32_Process -Filter "Name='mihomo.exe' OR Name='verge-mihomo.exe'"; ConvertTo-Json -InputObject @($p | Select-Object ProcessId,ParentProcessId,ExecutablePath) -Compress`));
const owner = (port) => Number(ps(`(Get-NetTCPConnection -LocalAddress 127.0.0.1 -LocalPort ${port} -State Listen -ErrorAction Stop).OwningProcess`));
const run = (file, args, opts = {}) => execFileSync(file, args, { stdio: 'inherit', ...opts });

async function reserve() {
  const server = createServer();
  await new Promise((resolve, reject) => server.once('error', reject).listen(0, '127.0.0.1', resolve));
  return { port: server.address().port, close: () => new Promise((resolve) => server.close(resolve)) };
}

async function poll(label, check) {
  let last;
  for (const deadline = Date.now() + 45_000; Date.now() < deadline;) {
    try {
      const result = await check();
      if (result) return result;
    } catch (error) { last = error; }
    await sleep(350);
  }
  throw new Error(`Timed out: ${label}`, { cause: last });
}

async function json(url) {
  const response = await fetch(url, { signal: AbortSignal.timeout(2000) });
  assert.ok(response.ok, `HTTP ${response.status} from ${url}`);
  return response.json();
}

let app;
let browser;
try {
  assert.deepEqual(mihomo(), [], 'Runner already has Mihomo; refuse to start');
  await mkdir(deployment, { recursive: true });
  const archive = join(temp, 'mihomo.zip');
  const url = `https://github.com/MetaCubeX/mihomo/releases/download/${version}/mihomo-windows-amd64-${version}.zip`;
  run('curl.exe', ['-fLsS', '--max-time', '120', '-o', archive, url]);
  assert.equal(createHash('sha256').update(await readFile(archive)).digest('hex'), hash);
  console.log(`Official Mihomo ${version} archive SHA-256: ${hash}`);
  run(join(process.env.SystemRoot, 'System32', 'tar.exe'), ['-xf', archive, '-C', deployment]);
  await rename(join(deployment, 'mihomo-windows-amd64.exe'), exe);
  run('go.exe', ['build', '-o', appExe, '.']);
  run('cmd.exe', ['/d', '/c', 'npm install --no-save --no-audit --no-fund --ignore-scripts playwright-core@1.56.1'], { cwd: temp });
  const { chromium } = await import(pathToFileURL(join(temp, 'node_modules', 'playwright-core', 'index.mjs')).href);

  const appPort = await reserve();
  const ctlPort = await reserve();
  const base = `http://127.0.0.1:${appPort.port}`;
  const ctl = `http://127.0.0.1:${ctlPort.port}`;
  const api = `${base}/admin/api/v1/proxies/mihomo`;
  await writeFile(config, `allow-lan: false\nmode: direct\nexternal-controller: 127.0.0.1:${ctlPort.port}\nproxies: []\nproxy-groups: []\nrules:\n  - MATCH,DIRECT\n`);
  run(exe, ['-t', '-d', deployment, '-f', config], { cwd: deployment, timeout: 30_000 });
  console.log(`Official Mihomo ${version} configuration preflight passed`);
  await appPort.close();
  await ctlPort.close();
  app = spawn(appExe, [], {
    cwd: temp, windowsHide: true, stdio: 'ignore',
    env: {
      SystemRoot: process.env.SystemRoot, SystemDrive: process.env.SystemDrive,
      PATH: join(process.env.SystemRoot, 'System32'), TEMP: temp, TMP: temp,
      USERPROFILE: temp, APPDATA: temp, LOCALAPPDATA: temp, PROGRAMFILES: temp,
      AI_WEB_FREE_ISOLATED: 'true', SERVER_HOST: '127.0.0.1', SERVER_PORT: String(appPort.port),
      MIHOMO_CONFIG_PATH: config, MIHOMO_API_URL: ctl, NO_PROXY: '*',
    },
  });
  await new Promise((resolve, reject) => app.once('spawn', resolve).once('error', reject));
  const before = await poll('isolated application status', () => json(`${api}/status`));
  assert.equal(owner(appPort.port), app.pid);
  assert.deepEqual(mihomo(), []);
  assert.equal(before.launch.state, 'not_running');
  assert.equal(before.launch.can_start, true);
  assert.equal(before.launch.executable, exe);
  assert.equal(before.launch.config_path, config);
  browser = await chromium.launch({ channel: 'msedge', headless: true });
  const context = await browser.newContext({ serviceWorkers: 'block' });
  await context.route('**/*', (route) => new URL(route.request().url()).origin === base ? route.continue() : route.abort());
  const page = await context.newPage();
  page.setDefaultTimeout(30_000);
  await page.goto(`${base}/#/network`);
  await page.getByRole('button', { name: /多端代理 \(Clash\/Mihomo\)/ }).click();
  const pathLabel = page.locator('code[title]').filter({ hasText: exe });
  await pathLabel.waitFor({ state: 'visible' });
  assert.equal(await pathLabel.getAttribute('title'), exe);
  const start = page.getByRole('button', { name: '一键启动 Mihomo', exact: true });
  await poll('enabled launch button', () => start.isEnabled({ timeout: 1000 }));
  console.log(`Browser before start: full executable path ${exe}; launch button enabled`);

  const [clicked] = await Promise.all([
    page.waitForResponse((r) => r.url() === `${api}/start` && r.request().method() === 'POST'),
    start.click(),
  ]);
  assert.equal(clicked.status(), 200);
  assert.equal((await clicked.json()).launch.state, 'starting');
  console.log('Browser click returned HTTP 200 / starting');
  const launched = await poll('Windows Mihomo child', () => mihomo().find((p) => p.ParentProcessId === app.pid && p.ExecutablePath?.toLowerCase() === exe.toLowerCase()));
  console.log(`Observed launched Windows PID ${launched.ProcessId}`);
  const runningVersion = await poll('Mihomo /version', () => json(`${ctl}/version`));
  assert.equal(runningVersion.version, version);
  const active = mihomo();
  assert.equal(active.length, 1);
  const pid = active[0].ProcessId;
  assert.equal(pid, launched.ProcessId);
  assert.equal(active[0].ParentProcessId, app.pid);
  assert.equal(active[0].ExecutablePath.toLowerCase(), exe.toLowerCase());
  assert.equal(owner(ctlPort.port), pid);
  console.log(`Clicked start returned starting; Windows PID ${pid}, controller ${ctl}/version returned ${runningVersion.version}`);

  await page.getByRole('button', { name: '检测 Mihomo 状态', exact: true }).click();
  await page.getByRole('status').filter({ hasText: 'Mihomo Controller 已就绪' }).waitFor({ state: 'visible' });
  assert.ok(await start.isDisabled());
  console.log('Browser after status refresh: controller ready, launch button disabled');

  const repeats = await Promise.all([1, 2].map(() => page.evaluate(async (url) => {
    const response = await fetch(url, { method: 'POST' });
    return [response.status, (await response.json()).launch.state];
  }, `${api}/start`)));
  assert.deepEqual(repeats, [[200, 'controller_ready'], [200, 'controller_ready']]);
  assert.deepEqual(mihomo().map((p) => p.ProcessId), [pid]);
  assert.equal(owner(ctlPort.port), pid);
  console.log(`Two repeated POSTs returned controller_ready; the only Mihomo PID remains ${pid}`);
} catch (error) {
  if (app?.pid) {
    try {
      const childPids = mihomo().filter((p) => p.ParentProcessId === app.pid && p.ExecutablePath?.toLowerCase() === exe.toLowerCase()).map((p) => p.ProcessId);
      console.error('Failure snapshot:', JSON.stringify({ appPid: app.pid, appExitCode: app.exitCode, childPids }));
    } catch {
      console.error('Failure snapshot unavailable: Windows process query failed');
    }
  }
  throw error;
} finally {
  try {
    await browser?.close();
  } finally {
    if (app?.pid && app.exitCode === null) {
      const stopped = new Promise((resolve) => app.once('exit', resolve));
      try {
        for (const p of mihomo()) {
          if (p.ParentProcessId === app.pid && p.ExecutablePath?.toLowerCase() === exe.toLowerCase()) process.kill(p.ProcessId);
        }
      } finally {
        app.kill();
        await stopped;
      }
    }
    await rm(temp, { recursive: true, force: true, maxRetries: 8, retryDelay: 350 });
  }
}
