export type Folder = { id: string; name: string; threads: string[] };
export type Organization = {
  collapsed: boolean;
  starred: string[];
  recentAgents: string[];
  folders: Folder[];
};

const unique = (value: unknown): string[] =>
  Array.isArray(value) ? [...new Set(value.filter((v) => typeof v === "string" && v.trim()))] : [];

export function readOrganization(raw?: Partial<Organization>): Organization {
  const folders: Folder[] = [];
  const used = new Set<string>();
  if (Array.isArray(raw?.folders)) {
    for (const f of raw.folders) {
      if (
        typeof f?.id !== "string" ||
        !f.id ||
        folders.some((other) => other.id === f.id) ||
        typeof f.name !== "string" ||
        !f.name.trim()
      )
        continue;
      const threads = unique(f.threads).filter((id) => !used.has(id));
      threads.forEach((id) => used.add(id));
      folders.push({ id: f.id, name: f.name.trim(), threads });
    }
  }
  return {
    collapsed: raw?.collapsed === true,
    starred: unique(raw?.starred),
    recentAgents: unique(raw?.recentAgents).slice(0, 4),
    folders,
  };
}

export function moveThread(folders: Folder[], thread: string, target: string) {
  if (target && !folders.some((f) => f.id === target)) return folders;
  return folders.map((f) => {
    const rest = f.threads.filter((id) => id !== thread);
    return { ...f, threads: f.id === target ? [thread, ...rest] : rest };
  });
}

export function reorderFolders(folders: Folder[], id: string, target: string) {
  const from = folders.findIndex((f) => f.id === id);
  const to = folders.findIndex((f) => f.id === target);
  if (from < 0 || to < 0 || from === to) return folders;
  const result = folders.slice();
  result.splice(to, 0, ...result.splice(from, 1));
  return result;
}

export const timeGroups = ["今天", "昨天", "过去 7 天", "更早"] as const;
export function timeGroup(date?: Date, now = new Date()) {
  if (!date || !Number.isFinite(date.getTime())) return "更早";
  // 按本地日历划分，夏令时切换日可能并非 24 小时。
  const midnight = (days: number) => new Date(now.getFullYear(), now.getMonth(), now.getDate() - days);
  return date >= midnight(0) ? "今天" : date >= midnight(1) ? "昨天" : date >= midnight(7) ? "过去 7 天" : "更早";
}

// 只检查光标前的短片段，普通输入不订阅整段草稿或会话消息。
export function commandAt(text: string, cursor: number) {
  const before = text.slice(Math.max(0, cursor - 64), cursor);
  const match =
    cursor < 64 && /^\/[^\s/]*$/.test(before) ? before : before.match(/(?:^|[\s\u3000-\u9fff，。！？])(@[^\s@]*)$/u)?.[1];
  return match ? { token: match, start: cursor - match.length, end: cursor } : undefined;
}

export function textReference(kind: string, title: string, value: string) {
  const text = value.trim();
  if (!text) return;
  const name = kind + " · " + title;
  return {
    name,
    type: "document",
    contentType: "text/plain",
    content: [{ type: "text" as const, text: "【引用" + name + "】\n" + text }],
  };
}
