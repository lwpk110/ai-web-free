import test from "node:test";
import assert from "node:assert/strict";
import { historyLayout } from "../src/lib/chat/historyLayout.ts";
import { replyChunks } from "../src/lib/chat/replyChunks.ts";
import { TextStreams, textFrames } from "../src/lib/chat/textStream.ts";

test("顶部消息和偏移跨前插、图片重排及分支变化恢复", () => {
  const sizes = new Map([
    ["a", 147],
    ["b", 526],
    ["c", 105],
  ]);
  const layout = historyLayout(["a", "b", "c"], sizes);
  assert.equal(layout.at(146.9), 0);
  assert.equal(layout.at(147), 1);
  assert.equal(layout.at(999), 2);
  const anchor = layout.capture(451);
  assert.deepEqual(anchor, { id: "b", index: 1, offset: 304, height: 526 });
  sizes.set("a", 308);
  const prepended = historyLayout(["older", "a", "b", "c"], sizes);
  assert.equal(prepended.restore(anchor), 152 + 308 + 304);
  assert.equal(historyLayout(["a", "d"], sizes).restore(anchor), 308);
  assert.equal(layout.restore(layout.capture(-18)), -18);
});

test("流式分段只复用已结束的内容，替换前缀时退回完整解析", () => {
  const code = "```ts\n" + "a".repeat(1200) + "\n\nconst b = 1;\n```\n\n";
  const card = '```openui\nroot = Card([TextContent("标题")])\n```\n\n';
  const source = code + card + "新段落\n";
  let chunks;
  for (let n = 0; n < source.length; n += 17) {
    chunks = replyChunks(source.slice(0, n), chunks);
    assert.equal(chunks.blocks.join(""), source.slice(0, n));
  }
  chunks = replyChunks(source, chunks);
  assert.deepEqual(chunks.blocks, [code, card, "新段落\n"]);
  assert.deepEqual(replyChunks("最终清洗", chunks).blocks, ["最终清洗"]);
  for (const raw of ["- " + "a".repeat(1024) + "\n\n- 同一列表\n", "<box>\n" + source, "root = Card([\n" + source]) {
    assert.deepEqual(replyChunks(raw).blocks, [raw]);
  }
});

test("同批增量合并，消费者暂停时产生的尾包不会丢失，也不重复发起请求", async () => {
  let push,
    finish,
    calls = 0;
  const frames = textFrames(
    (publish) =>
      new Promise((resolve) => {
        calls++;
        push = publish;
        finish = resolve;
      }),
    60000,
  );
  const first = frames.next();
  push("一");
  push("一二");
  assert.deepEqual(await first, { done: false, value: "一二" });
  push("一二三");
  const next = frames.next();
  finish("一二三四");
  assert.deepEqual(await next, { done: true, value: "一二三四" });
  assert.equal(calls, 1);
});

test("断流取消计时并立即交出尚未显示的文字，再报告原始错误", async () => {
  let push, fail;
  const frames = textFrames(
    (publish) =>
      new Promise((_, reject) => {
        push = publish;
        fail = reject;
      }),
    60000,
  );
  const first = frames.next();
  push("首包");
  assert.equal((await first).value, "首包");
  const next = frames.next();
  push("首包和尾部");
  fail(new Error("断流"));
  assert.equal((await next).value, "首包和尾部");
  await assert.rejects(frames.next(), /断流/);
});

test("主动停止仅取消对应的读取，runtime 取消向下传递，旧读取释放不影响新读取", () => {
  const registry = new TextStreams();
  const runtime = new AbortController();
  const first = registry.open("a", runtime.signal);
  const second = registry.open("b", runtime.signal);
  assert.ok(registry.stop("a"));
  assert.ok(first.signal.aborted);
  assert.ok(!runtime.signal.aborted && !second.signal.aborted);
  const replacement = registry.open("a", runtime.signal);
  first.close();
  assert.ok(registry.stop("a") && replacement.signal.aborted);
  runtime.abort();
  assert.ok(second.signal.aborted);
  replacement.close();
  second.close();
  assert.ok(!registry.stop("a") && !registry.stop("b"));
});

test("身份切换时终止所有活动读取，不影响新身份的请求", () => {
  const streams = new TextStreams();
  const parent = new AbortController();
  const a = streams.open("a", parent.signal);
  const b = streams.open("b", parent.signal);
  streams.stopAll();
  assert.ok(a.signal.aborted && b.signal.aborted);
  assert.equal(parent.signal.aborted, false);
  assert.equal(streams.stop("a"), false);
  const next = streams.open("a", parent.signal);
  a.close();
  assert.equal(next.signal.aborted, false);
  next.close();
  b.close();
});
