"""用同一脚本分别指定两份生产 dist。只读本地静态资源，历史、图片和流均为合成数据。"""

import argparse
import json
import os
from pathlib import Path
import signal
import subprocess
import sys
from urllib.parse import parse_qs, urlsplit

from playwright.sync_api import sync_playwright

MODEL = "gpt-4o"
ORIGIN = "http://127.0.0.1:49173"
BLOCK = "### 发布检查\n\n覆盖 **核心路径** 与 `TypeScript` 示例。\n\n- 验证键盘焦点\n- 检查历史记录\n\n```ts\nconst ready = true;\n```\n\n"


def fixture(case):
    size = 2 if case == "long" else int(case)
    messages = []
    for i in range(size):
        body = f"第 {i} 条 · " + ("请整理测试清单" if i % 2 == 0 else "确认 **桌面和手机** 上的输入与滚动表现。")
        if i % 6 == 3:
            body += "\n\n" + BLOCK
        if i % 40 == 9:
            body += "\n\n![合成配图](http://127.0.0.1:49173/sample.svg)"
        if i % 100 == 11:
            body += '\n\n```openui\nroot = Card([TextContent("检查结果")])\n```'
        if case == "long" and i == 1:
            body += "\n\n" + BLOCK * 500
        if i == size - 1:
            body += "\n\n历史尾部"
        msg = dict(id=f"m{i}", parent_id=f"m{i-1}" if i else None,
                   role="assistant" if i % 2 else "user", model=MODEL, content=body)
        if i % 30 == 5:
            msg["parts_json"] = json.dumps([
                dict(type="tool-call", toolCallId=f"t{i}", toolName="检查", args={}, argsText="{}", result="完成"),
                dict(type="text", text=body)])
        messages.append(msg)
    messages.insert(-1, dict(id="alternate", parent_id=f"m{size-2}", role="assistant", content="备选分支"))
    return dict(id="history", title="浏览器回归", model=MODEL, head_message_id=f"m{size-1}"), messages


# 在页面内按时钟持续推送，避免 Playwright 一次性 fulfill SSE 导致所有 delta 落在同一个任务。
STREAM = r"""
const realFetch = window.fetch;
window.fetch = (url, init) => {
  if (url !== "/admin/api/v1/chat/completions" && url !== "/v1/chat/completions") return realFetch(url, init);
  window.sent = JSON.parse(init.body);
  const encoder = new TextEncoder();
  const stream = new ReadableStream({
    start(controller) {
      let n = 0;
      const timer = setInterval(() => {
        const content = ++n === 240 ? "增量流式尾部" : "增量" + n + " " + (window.extra || (n%8 ? "" : "\n\n"));
        window.received = n;
        const delta = JSON.stringify({choices:[{delta:{content}}]});
        controller.enqueue(encoder.encode("data: "+delta+"\n\n"));
        if (n === 240) {
          clearInterval(timer);
          if (window.ending === "error") controller.enqueue(encoder.encode('data: {"error":{"message":"模拟错误"}}\n\n'));
          else if (!window.ending) controller.enqueue(encoder.encode("data: [DONE]\n\n"));
          controller.close();
        }
      }, 5);
      init.signal.addEventListener("abort", () => {clearInterval(timer);controller.error(init.signal.reason)}, {once:true});
    }
  });
  return Promise.resolve(new Response(stream, {headers:{"Content-Type":"text/event-stream"}}));
};
window.paint = () => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve(performance.now()))));
window.measureOpen = async label => {
  const t = performance.now();
  [...document.querySelectorAll(".chat-sidebar button")].find(b=>b.textContent.trim()===label).click();
  while (!document.querySelector(".chat-log")?.textContent.includes("历史尾部")) await new Promise(requestAnimationFrame);
  return Math.round(await paint()-t);
};
window.p95 = times => Math.round(times.sort((a,b)=>a-b)[Math.ceil(.95*times.length)-1]);
"""


def setup(browser, dist, case, width=1440):
    page = browser.new_page(viewport={"width": width, "height": 844}, is_mobile=width < 640,
                            has_touch=width < 640, service_workers="block")
    page.set_default_timeout(10000)
    page.add_init_script(STREAM)
    if case == "long":
        page.add_init_script("window.extra=" + json.dumps("\n\n" + BLOCK))
    page.add_init_script('localStorage.setItem("ai_web_free_theme_mode", "light")')
    thread, messages = fixture(case)
    response = json.dumps(dict(conversation=thread, messages=messages), ensure_ascii=False)
    errors = []
    page.on("pageerror", lambda e: errors.append(str(e)))

    def route(req):
        url = urlsplit(req.request.url)
        if f"{url.scheme}://{url.netloc}" != ORIGIN:
            return req.abort()
        path = url.path
        data = {}
        if path == "/" or path.startswith("/assets/"):
            file = (dist / (path.lstrip("/") or "index.html")).resolve()
            if dist in file.parents and file.is_file():
                return req.fulfill(path=file)
            return req.abort()
        if path == "/sample.svg":
            return req.fulfill(content_type="image/svg+xml", body='<svg xmlns="http://www.w3.org/2000/svg" width="320" height="160"><rect width="320" height="160" fill="teal"/></svg>')
        if path.endswith("/models"):
            data = {"data": [dict(id=MODEL, provider="chatgpt", availability="available",
                                  capabilities=dict(images=True, tools=True))]}
        elif path.endswith("/conversations"):
            data = {"conversations": [] if "archived" in url.query else [thread]}
        elif path.endswith("/conversations/history") and req.request.method == "GET":
            return req.fulfill(body=response, content_type="application/json")
        elif path.endswith("/chat/search"):
            term = parse_qs(url.query)["q"][0]
            data = {"hits": [dict(conversation_id="history", conversation_title=thread["title"],
                                  message_id="alternate" if term == "备选分支" else "m10", role="user", snippet=term)]}
        return req.fulfill(json=data)

    page.route("**/*", route)
    page.goto(ORIGIN + "/#/chat")
    if width < 640:
        page.get_by_title("展开会话列表").click()
    page.locator(".chat-sidebar").get_by_role("button", name=thread["title"], exact=True).wait_for()
    return page, errors


def benchmark(page, result):
    cdp = page.context.new_cdp_session(page)

    def heap():
        cdp.send("HeapProfiler.collectGarbage")
        return round(cdp.send("Runtime.getHeapUsage")["usedSize"] / 1048576, 1)

    result["heapStart"] = heap()
    result["firstMs"] = page.evaluate('measureOpen("浏览器回归")')
    result["mounted"] = page.locator(".chat-log .chat-actions").count()
    result["heapOpen"] = heap()
    page.locator(".chat-sidebar").get_by_role("button", name="新对话", exact=True).click()
    page.locator(".chat-welcome").wait_for()
    result["switchMs"] = page.evaluate('measureOpen("浏览器回归")')
    draft = page.get_by_role("textbox", name="消息", exact=True)
    draft.focus()
    page.evaluate("""() => {
      window.latency = [];
      document.addEventListener("input", async e => {
        const t = performance.now(), value = e.target.value;
        const end = await paint();
        if (e.target.value === value) latency.push(end-t);
      }, true)
    }""")
    for i in range(30):
        page.keyboard.insert_text("测")
        page.wait_for_function("n=>latency.length>n", arg=i)
    result["inputP95"] = page.evaluate("p95(latency)")
    result.update(page.evaluate("""async () => {
      const el = document.querySelector('.chat-log');
      const frame = () => new Promise(requestAnimationFrame);
      const start = await frame(), durations = [];
      let prev = start;
      while(prev - start < 2400) {
        el.scrollTop -= 64;
        const now = await frame();
        durations.push(now-prev);
        prev = now;
      }
      el.scrollTop = el.scrollHeight;
      await paint();
      return {fps: Math.round(durations.length*1000/(prev-start)), frameP95:p95(durations)};
    }"""))
    page.evaluate("""() => {
      window.commits = 0;
      window.monitor = new MutationObserver(() => {
        if (!window.live?.isConnected) {
          const node = [...document.querySelectorAll(".chat-log .copilot-md")].at(-1);
          if (node?.textContent.includes("增量")) window.live = node.closest(".group");
        }
        const last = window.live?.textContent;
        if (last?.includes("增量") && last !== window.prev) {
          commits++;
          window.prev = last;
          window.firstDelta ??= performance.now();
        }
      });
      monitor.observe(document.querySelector('.chat-log'), {subtree:true, characterData:true, childList:true});
      window.start = performance.now();
    }""")
    draft.press("Enter")
    page.wait_for_function('window.prev?.includes("流式尾部")', timeout=20000)
    result.update(page.evaluate("""async () => {
      monitor.disconnect();
      return {updates:commits, firstDeltaMs:Math.round(firstDelta-start), streamMs:Math.round(await paint()-start),
              context:sent.messages.length};
    }"""))
    result["heapEnd"] = heap()


def verify(page, width, shots):
    def button(name):
        return page.get_by_role("button", name=name, exact=True)

    def settle():
        page.evaluate("paint()")
        page.wait_for_timeout(160)

    def switch(name):
        if not page.locator(".chat-sidebar").is_visible():
            page.get_by_title("展开会话列表").click()
        page.locator(".chat-sidebar").get_by_role("button", name=name, exact=True).click()
        settle()

    def screenshot(label):
        if shots:
            shots.mkdir(exist_ok=True, parents=True)
            page.screenshot(path=shots / f"{width}-{label}.png")

    def search(term):
        page.keyboard.press("Control+Shift+f")
        page.locator("dialog[open] input").fill(term)
        page.locator("dialog [data-hit]").first.click()
        settle()

    log = page.locator(".chat-log")
    draft = page.get_by_role("textbox", name="消息", exact=True)
    switch("浏览器回归")
    page.get_by_text("历史尾部", exact=True).wait_for()
    settle()
    assert log.locator(".chat-actions").count() < 30
    assert log.evaluate("e=>e.scrollHeight-e.scrollTop-e.clientHeight<4")
    assert page.evaluate("document.documentElement.scrollWidth<=innerWidth")
    screenshot("tail")
    # 跳到底部时，上一帧测量到的行高可能尚未提交，不能让旧锚点抢回位置。
    for _ in range(3):
        log.evaluate("""async e=>{
          for(let i=0;i<28;i++) {
            e.scrollTop-=86;
            await new Promise(requestAnimationFrame);
          }
          e.scrollTop=e.scrollHeight;
        }""")
        settle()
        assert log.evaluate("e=>e.scrollHeight-e.scrollTop-e.clientHeight<4")
    log.focus()
    log.press("Home")
    page.locator('[data-chat-id="m0"]').wait_for()
    log.press("End")
    page.locator('[data-chat-id="m199"]').wait_for()
    settle()
    button("上一分支").click()
    page.get_by_text("备选分支", exact=True).wait_for()
    button("下一分支").click()
    page.get_by_text("历史尾部", exact=True).wait_for()
    search("备选分支")
    page.get_by_text("备选分支", exact=True).wait_for()
    button("下一分支").click()
    search("第 10 条")
    line = page.locator('[data-chat-id="m10"]')
    line.wait_for()
    assert abs(line.bounding_box()["y"] - log.bounding_box()["y"]) < 5
    screenshot("search")
    page.locator('[data-chat-id="m11"] .openui-scope').wait_for()
    button("DSL 源码").click()
    assert "root =" in page.locator('[data-chat-id="m11"] pre').inner_text()
    log.evaluate("e=>e.scrollTop=0")
    settle()
    first = page.locator('[data-chat-id="m0"] .chat-bubble')
    assert first.evaluate("""e=>{
      const sel=getSelection();sel.selectAllChildren(e);
      return sel.toString().includes("请整理");
    }""")
    page.keyboard.press("Control+c")
    assert "请整理" in page.evaluate("navigator.clipboard.readText()")
    page.evaluate("getSelection().removeAllRanges()")
    page.locator('[data-chat-id="m1"] [title="复制全文"]').click()
    assert "第 1 条" in page.evaluate("navigator.clipboard.readText()")
    assert "检查" in page.locator('[data-chat-id="m5"]').inner_text()
    page.locator('[data-chat-id="m0"]').get_by_text("编辑并分叉").click()
    edit = log.locator("textarea")
    edit.fill("保留编辑状态")
    button("↓ 回到最新").click()
    settle()
    assert edit.input_value() == "保留编辑状态"
    assert button("渲染视图").count() == 1
    log.evaluate("e=>e.scrollTop=0")
    settle()
    button("取消").click()
    page.keyboard.press("Control+f")
    page.wait_for_function('document.querySelectorAll(".chat-log .chat-actions").length===200')
    assert page.evaluate('window.find("第 120 条",false,false,true)')
    screenshot("find")
    page.evaluate("getSelection().removeAllRanges()")
    button("对话详情").click()
    page.get_by_label("展开全部消息", exact=False).uncheck()
    page.keyboard.press("Escape")
    settle()
    assert log.locator(".chat-actions").count() < 30
    search("第 10 条")
    log.evaluate("e=>e.scrollTop+=43")
    settle()
    before = line.bounding_box()["y"]
    switch("新对话")
    switch("浏览器回归")
    assert abs(before - line.bounding_box()["y"]) < 4
    # 改动锚点上方图片的实际高度，模拟慢加载和重排。
    page.locator('[data-chat-id="m9"] img').evaluate('e=>e.style.height="82px"')
    settle()
    assert abs(before - line.bounding_box()["y"]) < 4
    draft.fill("继续")
    draft.evaluate("""e=>{
      e.dispatchEvent(new CompositionEvent("compositionstart",{bubbles:true}));
      e.dispatchEvent(new KeyboardEvent("keydown",{key:"Enter",isComposing:true,bubbles:true}));
      e.dispatchEvent(new CompositionEvent("compositionend",{bubbles:true}));
    }""")
    assert page.evaluate("!window.sent")
    draft.press("Enter")
    page.wait_for_function('window.sent && document.querySelector(".chat-log").textContent.includes("增量")')
    assert page.evaluate("sent.messages.length===202 && sent.messages[1].content.includes('第 0 条')")
    assert abs(before - line.bounding_box()["y"]) < 4
    button("↓ 回到最新").click()
    settle()
    screenshot("stream")
    page.wait_for_function('document.querySelector(".chat-log").textContent.includes("流式尾部")')
    settle()
    assert log.evaluate("e=>e.scrollHeight-e.scrollTop-e.clientHeight<4")
    for ending in ("error", "eof", "cancel", "escape"):
        page.evaluate("mode=>{window.ending=mode;window.received=0}", ending)
        draft.fill("验证" + ending)
        draft.press("Enter")
        page.wait_for_function("window.received>16")
        if ending == "cancel":
            button("停止生成").click()
        elif ending == "escape":
            draft.press("Escape")
        button("发送").wait_for()
        settle()
        last = log.locator("[data-chat-id]").last.inner_text()
        if ending in ("cancel", "escape"):
            n = page.evaluate("window.received")
            assert 16 < n < 240 and last.split('增量')[-1].split()[0] == str(n) and "已停止" in last, (ending, n, last[-150:])
        else:
            assert "流式尾部" in last and "请求执行中断" in last, last[-150:]
    screenshot("stop")
    print(width, "搜索、分支、复制、编辑、卡片、原生查找、恢复、上翻与流终态通过", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dist", type=Path, default=Path(__file__).resolve().parents[1] / "dist")
    parser.add_argument("--cases", nargs="+", default=["100", "500", "1000", "5000", "long"])
    parser.add_argument("--timeout", type=int, default=90)
    parser.add_argument("--verify", action="store_true")
    parser.add_argument("--shots", type=Path)
    parser.add_argument("--child")
    args = parser.parse_args()
    if args.verify:
        with sync_playwright() as p:
            browser = p.chromium.launch(executable_path=os.getenv("CHROME_PATH"))
            for width in (1440, 390):
                page, errors = setup(browser, args.dist.resolve(), "200", width)
                page.context.grant_permissions(["clipboard-read", "clipboard-write"], origin=ORIGIN)
                try:
                    verify(page, width, args.shots)
                    assert not errors, errors
                except Exception:
                    print(errors, page.locator(".chat-log").inner_text()[-600:])
                    raise
                finally:
                    page.close()
            browser.close()
        return
    if args.child:
        result = {"case": args.child}
        with sync_playwright() as p:
            browser = p.chromium.launch(executable_path=os.getenv("CHROME_PATH"))
            result["chrome"] = browser.version
            try:
                page, errors = setup(browser, args.dist.resolve(), args.child)
                benchmark(page, result)
                assert not errors, errors
            except Exception as e:
                result["error"] = str(e)[:450]
            finally:
                print(json.dumps(result, ensure_ascii=False), flush=True)
                browser.close()
        return
    for case in args.cases:
        with subprocess.Popen([sys.executable, __file__, "--dist", str(args.dist), "--child", case],
                              start_new_session=True) as proc:
            try:
                if proc.wait(timeout=args.timeout):
                    print(json.dumps(dict(case=case, error="子进程失败")), flush=True)
            except subprocess.TimeoutExpired:
                os.killpg(proc.pid, signal.SIGKILL)
                print(json.dumps(dict(case=case, error=f"超过 {args.timeout}s")), flush=True)


if __name__ == "__main__":
    main()
