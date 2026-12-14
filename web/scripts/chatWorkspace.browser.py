"""构建 web 后使用 Python Playwright 和 Chromium 回归主对话。所有页面请求都在浏览器内拦截。"""

import os
import re
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright

DIST = Path(__file__).resolve().parents[1] / "dist"


def exercise(browser, width, theme):
    page = browser.new_page(
        viewport={"width": width, "height": 844},
        is_mobile=width < 640,
        has_touch=width < 640,
        service_workers="block",
    )
    errors = []
    calls = []
    page.on("pageerror", lambda error: errors.append(str(error)))
    page.add_init_script(f'localStorage.setItem("ai_web_free_theme_mode", "{theme}")')
    thread = {"id": "old", "title": "旧会话", "model": "fixed", "head_message_id": "199"}
    messages = [
        {
            "id": str(i),
            "parent_id": str(i - 1) if i else None,
            "role": "assistant" if i % 2 else "user",
            "model": "historical",
            "content": f"消息 {i}",
        }
        for i in range(200)
    ]

    def serve(route):
        url = urlsplit(route.request.url)
        if url.hostname != "127.0.0.1":
            return route.abort()
        path = url.path
        if path == "/" or path.startswith("/assets/"):
            file = (DIST / (path.lstrip("/") or "index.html")).resolve()
            if DIST in file.parents and file.is_file():
                return route.fulfill(path=file)
            return route.abort()
        data = {}
        if path in ("/admin/api/v1/chat/models", "/v1/models"):
            data = {"data": [
                {"id": name, "provider": "chatgpt", "availability": "available",
                 "capabilities": {"images": True, "tools": True}}
                for name in ("fixed", "other")
            ]}
        elif path.endswith("/presets"):
            data = {"presets": [{"id": "writer", "name": "写作助手", "description": "调整语气"}]}
        elif path.endswith("/conversations"):
            data = {"conversations": [] if "archived" in url.query else [thread]}
        elif path.endswith("/conversations/old"):
            if route.request.method == "PATCH":
                thread.update(route.request.post_data_json)
                data = thread
            else:
                data = {"conversation": thread, "messages": messages}
        elif path in ("/admin/api/v1/chat/completions", "/v1/chat/completions"):
            calls.append(path)
            return route.abort()
        return route.fulfill(json=data)

    page.route("**/*", serve)
    page.goto("http://127.0.0.1/#/chat")

    def button(name):
        return page.get_by_role("button", name=name, exact=True)

    def switch(title):
        if width < 640:
            page.get_by_title("展开会话列表").click()
        page.locator(".chat-sidebar").get_by_role("button", name=title, exact=True).click()

    draft = page.get_by_role("textbox", name="消息", exact=True)
    expect(button("发送")).to_be_disabled()
    draft.fill("/op")
    draft.press("Enter")
    expect(draft).to_have_value(re.compile("^/openui "))
    draft.fill("保留草稿 @写作")
    draft.press("Enter")
    chip = button("移除 Agent · 写作助手")
    expect(chip).to_be_visible()
    switch("旧会话")
    expect(page.get_by_text("消息 199", exact=True)).to_be_visible()
    expect(draft).to_have_value("")
    expect(chip).to_have_count(0)
    page.wait_for_timeout(200)
    # 记录 DOM 身份，避免只校验内容相同而漏掉长历史被整体替换。
    page.evaluate('window.originalRows = [...document.querySelectorAll(".chat-log .copilot-md")]')
    draft.press_sequentially("abcdefghijklmnop")
    model = page.get_by_role("button", name=re.compile("^选择模型，"))
    model.click()
    page.locator("dialog [data-pick]").filter(has_text="other").first.click()
    expect(model).to_be_focused()
    expect(model).to_contain_text("other")
    expect(draft).to_have_value("abcdefghijklmnop")
    assert page.evaluate("originalRows.length > 0 && originalRows.length < 20 && originalRows.every(el => el.isConnected)")
    expect(page.locator(".chat-log")).to_contain_text("historical")
    switch("新对话")
    expect(draft).to_have_value("保留草稿 ")
    chip.click()
    expect(chip).to_have_count(0)
    assert not calls and not errors, (calls, errors)
    page.close()
    print(f"{width} {theme} 通过")


if __name__ == "__main__":
    with sync_playwright() as p:
        browser = p.chromium.launch(executable_path=os.getenv("CHROME_PATH"))
        for width in (1440, 390):
            for theme in ("light", "dark"):
                exercise(browser, width, theme)
        browser.close()
