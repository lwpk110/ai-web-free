"""用构建后的主对话验证自动恢复、连续提问、固定选择和策略。所有请求都在本机拦截。"""

import argparse
import os
import re
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright


def exercise(browser, dist, shots, width, theme):
    page = browser.new_page(viewport={"width": width, "height": 844}, is_mobile=width < 640,
                            has_touch=width < 640, service_workers="block")
    page.set_default_timeout(8000)
    page.add_init_script(f'localStorage.setItem("ai_web_free_theme_mode", "{theme}")')
    calls, errors = [], []
    page.on("pageerror", lambda e: errors.append(str(e)))
    thread = dict(id="sample", title="折射与色散", model="auto")

    def serve(route):
        req = route.request
        url = urlsplit(req.url)
        if url.netloc != "127.0.0.1":
            return route.abort()
        path = url.path
        if path == "/" or path.startswith("/assets/"):
            file = (dist / (path.lstrip("/") or "index.html")).resolve()
            if dist in file.parents and file.is_file():
                return route.fulfill(path=file)
            return route.abort()
        data = {}
        if path == "/v1/models":
            data = {"data": [dict(id=name, display_name=name, provider="chatgpt", availability="available",
                                  capabilities=dict(images=True, tools=True)) for name in ("alpha", "beta", "auto")]}
        elif path.endswith("/conversations"):
            data = {"conversations": [] if "archived" in url.query else [thread]}
        elif path.endswith("/conversations/sample"):
            if req.method == "PATCH":
                thread.update(req.post_data_json)
                data = thread
            else:
                data = {"conversation": thread, "messages": []}
        elif path == "/v1/chat/completions":
            model = req.post_data_json["model"]
            calls.append((model, req.headers.get("x-chat-mode"), req.headers.get("x-chat-recovery")))
            headers = {"X-Request-ID": "diagnostic-" + str(len(calls))}
            if model == "alpha":
                return route.fulfill(status=503, headers=headers,
                                     json={"error": {"code": "no_account", "message": "private", "retryable": True}})
            text = "阳光进入雨滴会发生折射、反射和色散，不同颜色的光以不同角度离开雨滴。"
            return route.fulfill(headers=headers, json={"model": "reported-" + model,
                                                        "choices": [{"message": {"content": text}}]})
        return route.fulfill(json=data)

    def capture(name):
        if shots:
            shots.mkdir(exist_ok=True, parents=True)
            page.screenshot(path=shots / f"{width}-{theme}-{name}.png")

    page.route("**/*", serve)
    page.goto("http://127.0.0.1/#/chat")
    if width < 640:
        page.get_by_title("展开会话列表").click()
    page.locator(".chat-sidebar").get_by_role("button", name=thread["title"], exact=True).click()
    # 切换是异步的，不能向仍留在页面上的上一会话填写新问题。
    expect(page.locator(".chat-header h1")).to_have_text(thread["title"])
    draft = page.get_by_role("textbox", name="消息", exact=True)
    details = page.get_by_role("button", name=re.compile("^路由详情"))
    picker = page.get_by_role("button", name=re.compile("^选择模型，"))

    def send(text, count):
        draft.fill(text)
        page.get_by_role("button", name="发送", exact=True).click()
        expect(details).to_have_count(count)

    send("请简单解释彩虹的成因", 1)
    assert calls == [("alpha", "auto", "single"), ("beta", "auto", "single")], calls
    details.first.click()
    log = page.locator(".chat-log")
    for fragment in ("诊断 ID · diagnostic-1", "诊断 ID · diagnostic-2", "请求 beta", "响应报告 · reported-beta"):
        expect(log).to_contain_text(fragment)
    expect(log).not_to_contain_text("private")
    assert log.evaluate("el => el.scrollWidth <= el.clientWidth + 1")
    capture("route")
    send("为什么有七种颜色？", 2)
    assert len(calls) == 3 and calls[-1][0] == "beta", calls
    details.last.click()
    expect(log).to_contain_text("沿用当前分支的模型")
    picker.click()
    dialog = page.get_by_role("dialog", name="选择模型")
    dialog.get_by_role("button", name="额度优先", exact=True).click()
    dialog.get_by_label("额度首选").select_option(label="beta · chatgpt")
    assert dialog.evaluate("el => el.scrollWidth <= el.clientWidth + 1")
    capture("strategy")
    dialog.locator("[data-pick]").filter(has_text="alpha").click()
    expect(picker).to_contain_text("alpha")
    send("深度研究彩虹的成因", 3)
    assert len(calls) == 4 and calls[-1] == ("alpha", "fixed", None), calls
    expect(log).to_contain_text("暂不可用")
    picker.click()
    dialog.locator("[data-pick]").filter(has_text="auto").last.click()
    send("请继续解释", 4)
    assert len(calls) == 5 and calls[-1] == ("auto", "fixed", None), calls
    assert not errors, errors
    page.close()
    print(width, theme, "恢复、分支稳定性、路由详情、策略、固定与供应商 auto 通过")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dist", type=Path, default=Path(__file__).resolve().parents[1] / "dist")
    parser.add_argument("--shots", type=Path)
    args = parser.parse_args()
    with sync_playwright() as pw:
        browser = pw.chromium.launch(executable_path=os.getenv("CHROME_PATH"))
        for size in (1440, 390):
            for mode in ("light", "dark"):
                exercise(browser, args.dist.resolve(), args.shots, size, mode)
        browser.close()
