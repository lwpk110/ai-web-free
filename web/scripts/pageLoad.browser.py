"""对隔离空库的本地 Go 生产构建测量无缓存直达、首次切换和再次切换。

示例用法为 python3 web/scripts/pageLoad.browser.py --port 18958 --runs 5
使用同一份脚本对照基线时附加 --baseline 跳过优化后的资源断言。
"""

import argparse
import json
import urllib.request
from pathlib import Path
from statistics import median

from playwright.sync_api import sync_playwright

NAV = {"overview": "网关总览", "chat": "AI Copilot", "drama": "短剧创作工坊", "image": "图像创作工坊"}

# 在浏览器内按帧判断可用，排除自动化工具调度和等待填入草稿的时间。
INIT = """
performance.setResourceTimingBufferSize(1500)
window.start = window.readyAt = 0
document.addEventListener('click', e => {
  if (e.target.closest('aside nav button')) {
    window.start = performance.now()
    window.readyAt = 0
  }
}, true)
function sample() {
  const main = document.querySelector("main")
  const hash = location.hash.slice(2) || 'overview'
  if (!readyAt && main) {
    const visible = el => el && el.offsetWidth && el.offsetHeight && !el.disabled &&
      !el.readOnly && getComputedStyle(el).visibility !== 'hidden'
    const has = text => Array.from(main.querySelectorAll("button")).some(b => visible(b) && b.innerText.includes(text))
    if ((hash === 'overview' && has('Edge TTS') && has('刷新数据')) ||
        (hash === 'chat' && visible(main.querySelector('textarea[aria-label="消息"]')) &&
          has('新对话') && main.innerText.includes('没有符合条件')) ||
        (hash === 'drama' && has('能力设置') && visible(main.querySelector('.react-flow__node')) &&
          main.innerText.includes('拆本 LLM')) ||
        (hash === 'image' && Array.from(main.querySelectorAll('textarea')).some(visible) &&
          main.innerText.includes('暂无具备生图额度'))) {
      window.readyAt = performance.now()
    }
  }
  requestAnimationFrame(sample)
}
requestAnimationFrame(sample)
"""

METRICS = """() => {
  const res = performance.getEntriesByType('resource').filter(r => r.startTime >= window.start)
  const js = res.filter(r => r.name.endsWith(".js"))
  const sum = (arr, key) => arr.reduce((s, r) => s + r[key], 0)
  return {
    ms: Math.round(readyAt - start), requests: js.length,
    js: sum(js, "encodedBodySize"), raw: sum(js, "decodedBodySize"),
    css: sum(res.filter(r => r.name.endsWith(".css")), "encodedBodySize"),
    api: res.filter(r => r.name.includes("/admin/")).length,
    waterfall: res.map(r => [new URL(r.name).pathname, Math.round(r.startTime - start),
      Math.round(r.responseEnd - start), r.encodedBodySize])
  }
}"""


def measure(page, args, route, kind):
    if kind == "cold":
        path = "" if route == "overview" else "#/" + route
        page.goto(f"http://127.0.0.1:{args.port}/{path}", wait_until="commit")
    else:
        page.locator("aside nav button").filter(has_text=NAV[route]).first.click()
    page.wait_for_function("window.readyAt > window.start", timeout=12000)
    if route == "chat":
        draft = page.get_by_role("textbox", name="消息", exact=True)
        if kind == "again":
            assert draft.input_value() == "切换草稿保留"
        draft.fill("切换草稿保留")
        assert draft.input_value() == "切换草稿保留"
    # 给已发出的资源请求留出收尾时间，不计入内容可用时间。
    page.wait_for_timeout(380)
    result = page.evaluate(METRICS)
    if not args.baseline:
        paths = [entry[0] for entry in result["waterfall"]]
        assert not any("OpenUICard-" in path for path in paths)
        assert paths.count("/admin/api/v1/overview") <= 1
        assert paths.count("/admin/api/v1/providers") <= 1
        if kind == "again":
            assert result["requests"] == 0
        if kind == "cold":
            assert result["requests"] <= 18 and result["js"] < 650000
    return dict(result, route=route, kind=kind)


def api_post(port, path, payload):
    req = urllib.request.Request(
        f"http://127.0.0.1:{port}{path}",
        data=json.dumps(payload).encode("utf-8"),
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=10) as resp:
        return json.loads(resp.read().decode("utf-8"))


def seed_history_data(port):
    # 幂等检查：若已存在模拟对话则跳过重复写入。
    with urllib.request.urlopen(f"http://127.0.0.1:{port}/admin/api/v1/chat/conversations?page=1&limit=5", timeout=10) as resp:
        existing = json.loads(resp.read().decode("utf-8"))
        if any(c.get("id") == "hist-conv-openui" for c in existing.get("conversations", [])):
            return
    for i in range(1, 20):
        conv_id = f"hist-conv-{i:02d}"
        api_post(port, "/admin/api/v1/chat/conversations", {
            "id": conv_id,
            "title": f"模拟历史对话 {i:02d}",
            "model": "gpt-4o",
            "is_pinned": i == 18,
        })
        if i == 19:
            parent_id = ""
            for turn in range(1, 16):
                u_id = f"hist-u-{turn:02d}"
                a_id = f"hist-a-{turn:02d}"
                api_post(port, f"/admin/api/v1/chat/conversations/{conv_id}/messages/append", {
                    "message": {
                        "id": u_id,
                        "parent_id": parent_id,
                        "role": "user",
                        "content": f"第 {turn} 轮提问：请总结网关延迟、重试与节点健康度。",
                        "timestamp": 1700000000000 + turn * 2000,
                    },
                    "move_head": True,
                })
                api_post(port, f"/admin/api/v1/chat/conversations/{conv_id}/messages/append", {
                    "message": {
                        "id": a_id,
                        "parent_id": u_id,
                        "role": "assistant",
                        "content": (
                            f"### 第 {turn} 轮回复\n\n"
                            "- 网关首包前容灾切换正常，无下游断流。\n"
                            "- 节点健康度稳定，建议保持粘性代理绑定。\n\n"
                            "```json\n{\"turn\": " + str(turn) + ", \"status\": \"ok\"}\n```"
                        ),
                        "model": "gpt-4o",
                        "timestamp": 1700000000000 + turn * 2000 + 1000,
                    },
                    "move_head": True,
                })
                parent_id = a_id
    # 额外创建 2 条已归档对话，验证常规/归档列表加载。
    for j in (1, 2):
        api_post(port, "/admin/api/v1/chat/conversations", {
            "id": f"hist-arch-{j:02d}",
            "title": f"已归档历史 {j:02d}",
            "model": "gpt-4o",
        })
        req = urllib.request.Request(
            f"http://127.0.0.1:{port}/admin/api/v1/chat/conversations/hist-arch-{j:02d}",
            data=json.dumps({"is_archived": True}).encode("utf-8"),
            headers={"Content-Type": "application/json"},
            method="PATCH",
        )
        urllib.request.urlopen(req, timeout=10).close()

    # 包含 OpenUI 卡片的模拟对话。
    api_post(port, "/admin/api/v1/chat/conversations", {
        "id": "hist-conv-openui",
        "title": "OpenUI 卡片测试对话",
        "model": "gpt-4o",
    })
    api_post(port, "/admin/api/v1/chat/conversations/hist-conv-openui/messages/append", {
        "message": {
            "id": "openui-u-1",
            "parent_id": "",
            "role": "user",
            "content": "展示当前号池运行状态卡片",
            "timestamp": 1700000100000,
        },
        "move_head": True,
    })
    api_post(port, "/admin/api/v1/chat/conversations/hist-conv-openui/messages/append", {
        "message": {
            "id": "openui-a-1",
            "parent_id": "openui-u-1",
            "role": "assistant",
            "content": (
                "以下是实时状态卡片：\n\n"
                "```openui\n"
                "root = Card([header, overview, table])\n"
                "header = CardHeader(\"ChatGPT Web 免费号池运行状态\", \"实时号池监控与账号诊断\")\n"
                "overview = PoolOverviewCard(\"chatgpt\", \"号池核心指标\")\n"
                "table = AccountDiagnosticTable(\"chatgpt\")\n"
                "```"
            ),
            "model": "gpt-4o",
            "timestamp": 1700000101000,
        },
        "move_head": True,
    })


def new_throttled_page(browser):
    page = browser.new_page(viewport={"width": 1440, "height": 900})
    cdp = page.context.new_cdp_session(page)
    cdp.send("Network.enable")
    cdp.send(
        "Network.emulateNetworkConditions",
        {
            "offline": False,
            "latency": 60,
            "downloadThroughput": 1250000,
            "uploadThroughput": 625000,
        },
    )
    page.add_init_script("(() => {" + INIT + "})()")
    return page


def run_history_scenarios(browser, args):
    page = new_throttled_page(browser)
    errors = []
    page.on("pageerror", lambda error: errors.append(str(error)))

    # 1. 带 20+ 历史会话的 Chat 冷启动
    page.goto(f"http://127.0.0.1:{args.port}/#/chat", wait_until="commit")
    page.wait_for_function(
        """() => {
          const main = document.querySelector('main');
          const box = main?.querySelector('textarea[aria-label="消息"]');
          if (!box || box.disabled || box.offsetWidth === 0) return false;
          if (!main.innerText.includes('模拟历史对话 19')) return false;
          window.readyAt = performance.now();
          return true;
        }""",
        timeout=15000,
    )
    page.wait_for_timeout(380)
    res_cold = page.evaluate(METRICS)
    yield dict(res_cold, route="chat_hist", kind="cold")

    # 2. 打开含 30 条消息的模拟历史会话
    page.evaluate("() => { window.start = performance.now(); window.readyAt = 0; }")
    page.locator("main button, main [role='button']").filter(has_text="模拟历史对话 19").first.click()
    page.wait_for_function(
        """() => {
          const main = document.querySelector('main');
          if (!main || !main.innerText.includes('第 15 轮回复')) return false;
          window.readyAt = performance.now();
          return true;
        }""",
        timeout=15000,
    )
    page.wait_for_timeout(380)
    res_hist = page.evaluate(METRICS)
    yield dict(res_hist, route="chat_30msgs", kind="open")

    # 3. 首次真正显示 OpenUI 卡片
    page.evaluate("() => { window.start = performance.now(); window.readyAt = 0; }")
    page.locator("main button, main [role='button']").filter(has_text="OpenUI 卡片测试对话").first.click()
    page.wait_for_function(
        """() => {
          const scope = document.querySelector('main .openui-scope');
          if (!scope || !scope.innerText.includes('ChatGPT Web 免费号池运行状态')) return false;
          window.readyAt = performance.now();
          return true;
        }""",
        timeout=20000,
    )
    page.wait_for_timeout(380)
    res_card = page.evaluate(METRICS)
    yield dict(res_card, route="openui_card", kind="first")

    assert not errors, errors
    page.close()


def run(browser, args, include_empty=True, include_history=False):
    if include_empty:
        for path in NAV:
            page = new_throttled_page(browser)
            errors = []
            page.on("pageerror", lambda error: errors.append(str(error)))
            yield measure(page, args, path, "cold")
            if path == "overview":
                for dest in ("chat", "drama", "image"):
                    for kind in ("first", "again"):
                        yield measure(page, args, dest, kind)
                        yield measure(page, args, "overview", "back")
            assert not errors, errors
            page.close()
    if include_history:
        yield from run_history_scenarios(browser, args)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", type=int, required=True)
    parser.add_argument("--runs", type=int, default=5)
    parser.add_argument("--output", type=Path)
    parser.add_argument("--baseline", action="store_true")
    parser.add_argument("--with-history", action="store_true")
    args = parser.parse_args()
    with sync_playwright() as pw:
        browser = pw.chromium.launch()
        print("Chromium", browser.version)
        samples = [sample for _ in range(args.runs) for sample in run(browser, args, include_empty=True, include_history=False)]
        if args.with_history:
            seed_history_data(args.port)
            samples.extend(sample for _ in range(args.runs) for sample in run(browser, args, include_empty=False, include_history=True))
        browser.close()
    if args.output:
        args.output.write_text(json.dumps(samples, ensure_ascii=False), encoding="utf-8")
    fields = ("ms", "requests", "js", "raw", "css", "api")
    print("阶段 页面", *fields)
    for kind, route in sorted({(x["kind"], x["route"]) for x in samples}):
        rows = [x for x in samples if (x["kind"], x["route"]) == (kind, route)]
        print(kind, route, *(median(row[key] for row in rows) for key in fields))
