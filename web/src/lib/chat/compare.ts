import { fetchChatCatalog, streamChatCompletion } from "../../api/client.ts";
import { textFrames } from "./textStream.ts";
import { buildRows, modelConflict, modelKey, modelGroups, type ModelPolicy, type ModelRow } from "./modelPreferences.ts";

export function compareModels(policy: ModelPolicy) {
  if (policy.unavailable) return [];
  return modelGroups(policy.rows, policy.prefs, "", "", "推荐", false).flatMap(group => group.rows)
    .filter(row => !row.kind && row.id !== "auto" && row.availability === "available" && !modelConflict(row, policy.needs));
}

export type Answer = {
  text: string;
  model: string;
  choice: ModelRow;
  status: "running" | "complete" | "stopped" | "failed";
};

export async function compareQuestion(policy: ModelPolicy, keys: string[], question: string, apiKey: string | undefined,
  signal: AbortSignal, update: (index: number, answer: Answer) => void) {
  if (keys.length !== 2 || keys[0] === keys[1] || !question.trim()) throw new Error("请选择两个不同的模型和有效问题");
  // 同一份最新授权目录校验两边，任一失效都不发送问题。
  const catalog = await fetchChatCatalog(apiKey, signal);
  signal.throwIfAborted();
  const rows = compareModels({ ...policy, rows: buildRows(catalog, [], [], []) });
  const choices = keys.map(key => {
    const row = rows.find(r => modelKey(r) === key);
    if (!row) throw new Error("模型权限或可用状态已变化，请刷新目录后重试");
    return row;
  });
  await Promise.all(choices.map(async (choice, index) => {
    let answer: Answer = { model: choice.id, text: "", choice, status: "running" };
    const publish = (patch: Partial<Answer>) => {
      answer = { ...answer, ...patch };
      update(index, answer);
    };
    publish({});
    try {
      const frames = textFrames(push => streamChatCompletion({
        signal, apiKey, source: "override", mode: "fixed", model: choice.id, openuiMode: false,
        messages: [{ role: "user", content: question }],
        onModel: model => { if (model && model !== answer.model) publish({ model }); },
        onDelta: (_, text) => push(text),
      }));
      // 两个模型并发输出时共用主对话的刷新节奏，保留错误、取消前收到的最后一段。
      let frame = await frames.next();
      while (!frame.done) {
        publish({ text: frame.value });
        frame = await frames.next();
      }
      signal.throwIfAborted();
      publish({ text: frame.value, status: frame.value.trim() ? "complete" : "failed" });
    } catch {
      publish({ status: signal.aborted ? "stopped" : "failed" });
    }
  }));
}
