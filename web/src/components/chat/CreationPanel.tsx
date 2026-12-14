import { useState } from "react";
import { useAui } from "@assistant-ui/react";
import { ArrowUpRight, FolderHeart } from "lucide-react";
import { dispatchAssetToStudio, parseAssetVariables } from "../../lib/assetBridge";
import { dispatchDramaCanvas } from "../../lib/dramaCanvasBridge";
import { draftAsset, fillTemplate, studios, templateFields, templates, type Studio } from "../../lib/chat/creation";
import type { UserAsset } from "../../api/client";
import { ChatDialog } from "./ChatDialog";

export function TemplatePanel({ asset, openVault, close }: {
  asset?: UserAsset; openVault: () => void; close: () => void;
}) {
  const aui = useAui();
  const [selected, setSelected] = useState(asset ? -1 : 0);
  const [values, setValues] = useState(() => new Map(parseAssetVariables(asset).flatMap(v =>
    typeof v?.key === "string" && typeof v?.default_value === "string" ? [[v.key, v.default_value] as const] : [])));
  const text = templates[selected]?.text ?? asset?.content ?? asset?.description ?? "";
  const fields = templateFields(text);
  const preview = fillTemplate(text, values);
  function insert() {
    const composer = aui.composer();
    const current = composer.getState().text;
    composer.setText(current + (current && !current.endsWith("\n") ? "\n" : "") + preview);
    close();
  }
  return <ChatDialog variant="workbench" title="提示词模板" close={close}>
    <div className="work-stack">
      <div className="work-bar">
        <select className="chat-field flex-1" aria-label="选择模板" value={selected}
          onChange={e => { setSelected(Number(e.target.value)); setValues(new Map()); }}>
          {asset && <option value={-1}>{asset.title}</option>}
          {templates.map((t, i) => <option key={t.title} value={i}>{t.title}</option>)}
        </select>
        <button className="work-btn" onClick={openVault}><FolderHeart size={15}/>我的提示词</button>
      </div>
      {fields.map(field => <label key={field} className="block break-all">{field}
        <input className="chat-field w-full mt-1" value={values.get(field) || ""}
          onChange={e => setValues(new Map(values).set(field, e.target.value))} />
      </label>)}
      <p className="work-question">{preview || "模板没有可插入的正文"}</p>
      <div className="work-bar work-foot">
        <span className="work-note">保留原草稿和附件，未填字段可在输入框补充。</span>
        <button className="work-btn primary" disabled={!preview.trim()} onClick={insert}>插入草稿</button>
      </div>
    </div>
  </ChatDialog>;
}

export function StudioPanel({ initial, close }: { initial: string; close: () => void }) {
  const [target, setTarget] = useState<Studio>("image");
  const [text, setText] = useState(initial);
  function send() {
    const asset = draftAsset(target, text);
    if (target === "drama") {
      dispatchDramaCanvas({ type: "script", title: asset.title, text: asset.content, sourceView: "chat" });
    } else {
      dispatchAssetToStudio(target, asset, "prompt");
    }
    close();
  }
  return <ChatDialog title="送到创作工坊" variant="workbench" close={close}>
    <div className="work-stack">
      <div className="work-bar">
        {(Object.keys(studios) as Studio[]).map(key =>
          <button className="work-btn" key={key} aria-pressed={target === key} onClick={() => setTarget(key)}>{studios[key]}</button>)}
      </div>
      <textarea aria-label="工坊草稿" className="chat-field w-full" rows={8} value={text} onChange={e => setText(e.target.value)} />
      <p className="work-note">{target === "drama" ? "会将上方文本作为剧本导入短剧画布。" : "会替换目标工坊输入框里的文字，请先保留已有草稿。"}不会自动生成作品或更改原消息。</p>
      <div className="work-bar work-foot">
        <span>{text.trim().length.toLocaleString()} 字符</span>
        <button className="work-btn primary" disabled={!text.trim()} onClick={send}>送到{studios[target]}<ArrowUpRight size={15}/></button>
      </div>
    </div>
  </ChatDialog>;
}
