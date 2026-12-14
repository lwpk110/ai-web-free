"""用内存中的角色、会话和模型目录回归 Agent 工作台，拦截所有浏览器请求。"""

import argparse
import json
import os
from pathlib import Path
from urllib.parse import urlsplit

from playwright.sync_api import expect, sync_playwright


def exercise(browser, dist, shots, width, theme):
    page = browser.new_page(viewport={"width": width, "height": 844}, is_mobile=width < 640,
                            has_touch=width < 640, service_workers="block")
    page.set_default_timeout(6000)
    page.add_init_script(f'localStorage.setItem("ai_web_free_theme_mode", "{theme}")')
    calls, writes, errors = [], [], []
    page.on("pageerror", lambda e: errors.append(str(e)))
    page.on("dialog", lambda dialog: dialog.accept())
    thread = dict(id="sample", title="周报", model="plain", head_message_id="2")
    presets = [dict(id="old", name="旧角色", system_prompt="旧指令", revision=1),
               dict(id="builtin", name="内置角色", system_prompt="模板指令", is_builtin=True)]
    history = []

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
        if path in ("/admin/api/v1/chat/models", "/v1/models"):
            data = {"data": [dict(id=name, display_name=name, provider="demo", availability="available",
                                  capabilities=dict(images=name == "vision", tools=False)) for name in ("plain", "vision")]}
        elif path.endswith("/presets"):
            if req.method == "POST":
                body = req.post_data_json
                if body.get("id"):
                    assert body["id"] == "new" and body["revision"] == presets[-1]["revision"]
                    history.insert(0, presets.pop())
                data = dict(body, id="new", revision=len(history) + 1)
                presets.append(data)
            else:
                data = {"presets": presets}
        elif path.endswith("/presets/new/versions"):
            data = {"revision": len(history) + 1, "versions": history}
        elif path.endswith("/conversations"):
            data = {"conversations": [] if "archived" in url.query else [thread]}
        elif path.endswith("/conversations/sample"):
            if req.method == "PATCH":
                writes.append(path)
                thread.update(req.post_data_json)
                data = thread
            else:
                data = {"conversation": thread, "messages": [
                    dict(id="1", role="user", content="保密历史提问"),
                    dict(id="2", parent_id="1", role="assistant", content="保密历史回答")]}
        elif path in ("/admin/api/v1/chat/completions", "/v1/chat/completions"):
            calls.append(req.post_data_json)
            data = {"model": "plain", "choices": [{"message": {"content": "先总结变动，再列出可核实的待办。"}}]}
        elif "/messages" in path:
            writes.append(path)
        return route.fulfill(json=data)

    def capture(name):
        assert dialog.evaluate("d => [d,...d.querySelectorAll('.agent-body,fieldset,aside')].every(e=>e.scrollWidth<=e.clientWidth+1)")
        if shots:
            shots.mkdir(exist_ok=True, parents=True)
            page.screenshot(path=shots / f"{width}-{theme}-{name}.png")

    def button(name):
        return page.get_by_role("button", name=name, exact=True)

    def open_studio():
        button("选择 Agent").click()
        button("新建或管理 Agent").click()

    page.route("**/*", serve)
    page.goto("http://127.0.0.1/#/chat")
    if width < 640:
        page.get_by_title("展开会话列表").click()
    page.locator(".chat-sidebar").get_by_role("button", name="周报", exact=True).click()
    expect(page.locator(".chat-log")).to_contain_text("保密历史回答")
    composer = page.get_by_role("textbox", name="消息", exact=True)
    composer.fill("仅测试当前问题")
    dialog = page.get_by_role("dialog", name="Agent 工作台")
    button("选择 Agent").click()
    page.get_by_label("搜索角色").fill("旧角色")
    expect(page.locator("dialog")).to_contain_text("旧角色")
    expect(page.locator("dialog")).not_to_contain_text("内置角色")
    button("新建或管理 Agent").click()
    dialog.get_by_label("管理角色").select_option("old")
    expect(dialog.get_by_label("角色指令", exact=True)).to_have_value("旧指令")
    dialog.get_by_label("管理角色").select_option("builtin")
    expect(button("保存副本")).to_be_visible()
    button("新建").click()
    button("会议助理").click()
    capture("config")
    dialog.get_by_label("工具调用").check()
    expect(button("保存并使用")).to_be_disabled()
    dialog.get_by_label("工具调用").uncheck()
    button("资料与记忆").click()
    dialog.get_by_label("对话记忆").select_option("single")
    dialog.get_by_label("角色参考资料").fill("术语表")
    button("角色配置").click()
    button("AI 辅助").click()
    dialog.get_by_label("描述角色任务").fill("整理变动")
    button("生成角色指令").click()
    button("采用指令").click()
    assert "术语表" not in str(calls) and "保密历史" not in str(calls)
    if width < 640:
        button("试运行").click()
    dialog.get_by_label("测试问题").fill("周二交付视觉初稿，周五完成评审。")
    button("开始试运行").click()
    expect(dialog.locator(".agent-response")).to_contain_text("先总结变动")
    assert len(calls) == 2 and not writes and len(presets) == 2
    assert "术语表" in str(calls[-1]) and "保密历史" not in str(calls[-1])
    capture("preview")
    if width < 640:
        button("返回配置").click()
    button("保存").click()
    expect(dialog.get_by_label("管理角色")).to_have_value("new")
    dialog.get_by_label("角色名称").fill("周报编辑")
    button("保存").click()
    expect(dialog.locator(".agent-foot")).to_contain_text("v2")
    button("历史版本").click()
    expect(button("恢复到草稿")).to_be_visible()
    capture("versions")
    button("恢复到草稿").click()
    expect(dialog.get_by_label("角色名称")).to_have_value("会议助理")
    button("保存并使用").click()
    expect(button("选择 Agent")).to_contain_text("会议助理")
    expect(composer).to_have_value("仅测试当前问题")
    button("发送").click()
    expect(page.locator(".chat-log")).to_contain_text("先总结变动")
    assert len(calls) == 3 and calls[-1]["model"] == "plain"
    assert "术语表" in str(calls[-1]) and "保密历史" not in str(calls[-1])
    assert len(history) == 2 and presets[-1]["revision"] == 3
    open_studio()
    with page.expect_download() as downloaded:
        button("导出").click()
    data = json.loads(downloaded.value.path().read_text())
    assert data["name"] == "会议助理" and "id" not in data and "revision" not in data
    dialog.locator("input[type=file]").set_input_files(downloaded.value.path())
    expect(dialog.get_by_label("管理角色")).to_have_value("")
    expect(dialog.get_by_label("角色名称")).to_have_value("会议助理")
    assert not errors, errors
    page.close()
    print(width, theme, "模板、能力、AI 辅助、试运行隔离、版本、记忆、导入导出通过")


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
