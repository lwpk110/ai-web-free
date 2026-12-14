export type ReplyChunks = { source: string; blocks: string[]; tail: number };

// 只在解析器可以独立处理的空行处分段。跨空行的列表、围栏、裸 DSL 及 XML 保留原解析路径。
// 每个文本 part 只缓存自身上一次提交，终态清洗改写前缀时自动失效。
export function replyChunks(source: string, previous?: ReplyChunks): ReplyChunks {
  const reuse = previous && source.startsWith(previous.source) ? previous : undefined;
  const blocks = reuse ? reuse.blocks.slice(0, -1) : [];
  let start = reuse?.tail ?? 0;
  let fence = "";
  let afterCard = false;
  let list = false;
  let blank = false;
  if (source.length - start >= 1024 || source.includes("```openui", start)) {
    for (let i = start; i < source.length;) {
      const end = source.indexOf("\n", i);
      if (end < 0) break;
      const line = source.slice(i, end).trim();
      if (fence) {
        if (line.startsWith(fence)) fence = "";
      } else if (!line) {
        blank = true;
      } else {
        const item = /^(?:[-+*]|\d+[.)])\s/.test(line);
        if (blank && !(list && item) && (i - start >= 1024 || afterCard)) {
          blocks.push(source.slice(start, i));
          start = i;
          afterCard = false;
        }
        blank = false;
        list = item;
        const marker = /^(`{3,}|~{3,})/.exec(line);
        if (marker) {
          fence = marker[1];
          afterCard ||= /^```openui(?:-lang)?$/i.test(line);
        } else if (/<\/?[A-Za-z]|^\w+\s*=\s*[A-Z]/.test(line)) {
          break;
        }
      }
      i = end + 1;
    }
  }
  blocks.push(source.slice(start));
  return { source, blocks, tail: start };
}
