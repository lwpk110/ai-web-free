"""在模拟上游和本地构建中核对对比、分支写入、上下文、模板和工坊草稿。"""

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
    calls, writes, errors, media = [], [], [], []
    page.on("pageerror", lambda exc: errors.append(str(exc)))
    thread = dict(id="sample", title="旅行季刊", model="alpha", head_message_id="3")
    question = "怎样表现清晨的湖面？"
    history = ["保留画面比例", "排除旧文案", question, "原回答保留"]
    answer = "以贴近水面的低机位取景，让远山的倒影在晨光里逐渐清晰。"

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
                                  capabilities=dict(images=False, tools=False)) for name in ("alpha", "beta", "auto", *[f"model-{i}" for i in range(8)])]}
        elif path.endswith("/conversations"):
            data = {"conversations": [] if "archived" in url.query else [thread]}
        elif path.endswith("/conversations/sample"):
            data = {"conversation": thread, "messages": [
                dict(id=str(i), parent_id=str(i-1) if i else None,
                     role="user" if i % 2 == 0 else "assistant", content=text)
                for i, text in enumerate(history)]}
        elif path.endswith("/messages/append"):
            writes.append(req.post_data_json)
        elif path == "/admin/api/v1/assets":
            data = dict(items=[dict(type="prompt", title="季刊封面", content="场景为[地点]",
                                    variables_json=json.dumps([dict(key="地点", default_value="湖畔")]))])
        elif path in ("/admin/api/v1/chat/completions", "/v1/chat/completions"):
            calls.append(req.post_data_json)
            model = calls[-1]["model"]
            if len(calls) <= 2 and model == "alpha":
                return route.fulfill(status=503, json=dict(error=dict(message="私有诊断")))
            text = answer if model == "beta" else "远山近水，以留白表现雾气。"
            data = {"model": model, "choices": [{"message": {"content": text}}]}
        elif path.startswith("/v1/") and req.method == "POST":
            media.append(path)
        return route.fulfill(json=data)

    def button(name):
        return page.get_by_role("button", name=name, exact=True)

    def capture(name):
        assert dialog.evaluate("d => d.scrollWidth <= d.clientWidth + 1")
        if shots:
            shots.mkdir(exist_ok=True, parents=True)
            page.screenshot(path=shots / f"{width}-{theme}-{name}.png")

    page.route("**/*", serve)
    page.goto("http://127.0.0.1/#/chat")
    if width < 640:
        page.get_by_title("展开会话列表").click()
    page.locator(".chat-sidebar").get_by_role("button", name="旅行季刊", exact=True).click()
    log = page.locator(".chat-log")
    expect(log).to_contain_text(history[-1])
    dialog = page.locator("dialog[open]")
    composer = page.get_by_role("textbox", name="消息", exact=True)
    composer.fill("原草稿")
    button("添加引用").click()
    page.get_by_role("option", name="提示词模板").click()
    page.get_by_label("选择模板").select_option(label="视觉概念")
    dialog.get_by_role("textbox", name="主题").fill("清晨")
    capture("template")
    button("插入草稿").click()
    expect(composer).to_have_value("原草稿\n围绕清晨构思三组不同的画面。分别描述主体、构图、光线和色彩，最后输出可用于图像工坊的提示词。")
    button("添加引用").click()
    page.get_by_role("option", name="提示词模板").click()
    button("我的提示词").click()
    page.get_by_text("季刊封面", exact=True).click()
    expect(dialog.get_by_role("textbox", name="地点")).to_have_value("湖畔")
    button("插入草稿").click()
    assert composer.input_value().endswith("场景为湖畔")
    composer.fill("沿用构图")
    button("对比回答").last.click()
    page.get_by_label("搜索左侧模型").fill("beta")
    expect(dialog).to_contain_text("匹配 1 个模型")
    page.get_by_label("左侧模型", exact=True).select_option(label="beta · demo")
    expect(button("开始对比")).to_be_disabled()
    page.get_by_label("左侧模型", exact=True).select_option(label="alpha · demo")
    button("开始对比").click()
    expect(button("采用右侧回答")).to_be_enabled()
    expect(button("采用左侧回答")).to_be_disabled()
    expect(dialog).not_to_contain_text("私有诊断")
    assert len(calls) == 2 and not writes
    button("开始对比").click()
    expect(button("采用左侧回答")).to_be_enabled()
    assert len(calls) == 4 and all(c["messages"] == [dict(role="user", content=question)] for c in calls)
    assert button("采用右侧回答").evaluate("""b => {
        const rect = b.getBoundingClientRect();
        return b.contains(document.elementFromPoint(rect.x + rect.width / 2, rect.bottom - 3));
    }""")
    capture("compare")
    with page.expect_request("**/messages/append"):
        button("采用右侧回答").click()
    expect(log).to_contain_text(answer)
    expect(composer).to_have_value("沿用构图")
    assert len(calls) == 4 and len(writes) == 1 and writes[0]["move_head"]
    assert writes[0]["message"]["parentId"] == "2" and writes[0]["message"]["model"] == "beta"
    button("上一分支").click()
    expect(log).to_contain_text("原回答保留")
    button("下一分支").click()
    expect(log).to_contain_text(answer)
    button("管理上下文").click()
    button("固定 我 · 1").click()
    button("排除 助手 · 2").click()
    button("生成本地摘要").click()
    expect(dialog.get_by_label("历史摘要")).to_have_value(f"提问 · {question}\n回复 · {answer}")
    dialog.get_by_label("历史摘要").fill("已确认低机位取景")
    capture("context")
    button("应用上下文").click()
    button("发送").click()
    expect(log).to_contain_text("远山近水")
    assert len(calls) == 5 and calls[-1]["model"] == "alpha"
    sent = str(calls[-1]["messages"][1:])
    assert all(s in sent for s in ("保留画面比例", "已确认低机位取景", "沿用构图")), sent
    assert all(s not in sent for s in (question, answer, "排除旧文案", "原回答保留")), sent
    expect(log).to_contain_text("排除旧文案")
    button("送到工坊").last.click()
    button("语音工坊").click()
    dialog.get_by_label("工坊草稿").fill("清晨的湖畔")
    capture("studio")
    button("送到语音工坊").click()
    expect(page.locator('textarea[placeholder*="输入需要朗读"]')).to_have_value("清晨的湖畔")
    for name, selector in (("图像创作坊", "输入简短创意"), ("视频工坊", "描述画面主体")):
        page.evaluate("location.hash = '#/chat'")
        button("送到工坊").last.click()
        button(name).click()
        dialog.get_by_label("工坊草稿").fill("湖面波纹与倒影")
        button("送到" + name).click()
        expect(page.locator(f'textarea[placeholder*="{selector}"]')).to_have_value("湖面波纹与倒影")
    page.evaluate("location.hash = '#/chat'")
    page.evaluate("""window.addEventListener("aiwf:drama-canvas-import", e => window.scriptDraft = e.detail)""")
    button("送到工坊").last.click()
    button("短剧画布").click()
    button("送到短剧画布").click()
    page.wait_for_url("**/#/drama")
    script = page.evaluate("window.scriptDraft")
    assert script["sourceView"] == "chat" and script["type"] == "script" and "远山近水" in script["text"]
    assert not media and len(calls) == 5 and not errors, (media, errors)
    page.close()
    print(width, theme, "模板、资产、部分失败、采用分支、历史筛选和工坊草稿通过", flush=True)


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
