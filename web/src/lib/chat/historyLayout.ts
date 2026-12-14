export type HistoryAnchor = { id: string; index: number; offset: number; height: number };

// 只保存消息身份与几何信息，避免在滚动时触碰 assistant-ui 的正文和附件。
export function historyLayout(ids: readonly string[], heights: ReadonlyMap<string, number>) {
  const offsets = [0];
  const indices = new Map<string, number>();
  ids.forEach((id, index) => {
    indices.set(id, index);
    offsets.push(offsets[index] + (heights.get(id) ?? 152));
  });

  function at(top: number) {
    let lo = 0;
    let hi = ids.length;
    while (lo + 1 < hi) {
      const mid = (lo + hi) >>> 1;
      if (offsets[mid] <= top) lo = mid;
      else hi = mid;
    }
    return lo;
  }

  return {
    offsets,
    indices,
    total: offsets[ids.length],
    at,
    capture(top: number): HistoryAnchor {
      const index = at(top);
      return { id: ids[index], index, offset: top - offsets[index], height: offsets[index + 1] - offsets[index] };
    },
    restore(anchor: HistoryAnchor) {
      const index = indices.get(anchor.id);
      // 改写分支后原位置可能消失，尽量留在分叉处。
      if (index === undefined) return offsets[Math.min(anchor.index, ids.length)];
      return offsets[index] + Math.min(anchor.offset, Math.max(0, offsets[index + 1] - offsets[index] - 1));
    },
  };
}
