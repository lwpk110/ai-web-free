// assistant-ui 会丢弃 runtime abort 之后的所有 yield。用户主动停止时先取消读取，
// 让适配器在 runtime 仍接受结果时提交最后一批文本及 cancelled 状态。
export class TextStreams {
  private readonly readers = new Map<string, AbortController>();

  open(id: string | undefined, signal: AbortSignal) {
    const reader = new AbortController();
    const abort = () => reader.abort();
    if (signal.aborted) abort();
    else signal.addEventListener("abort", abort, { once: true });
    if (id) this.readers.set(id, reader);
    return {
      signal: reader.signal,
      close: () => {
        signal.removeEventListener("abort", abort);
        if (id && this.readers.get(id) === reader) this.readers.delete(id);
        abort();
      },
    };
  }

  stopAll() {
    for (const reader of this.readers.values()) reader.abort();
    this.readers.clear();
  }

  stop(id: string | undefined) {
    const reader = id && this.readers.get(id);
    if (!reader) return false;
    reader.abort();
    return true;
  }
}

// 首包和终态直接送达。每次只保留最新快照，即使生产者在消费者 yield 期间继续写入也不会丢失唤醒。
export async function* textFrames(read: (publish: (text: string) => void) => Promise<string>, interval = 48) {
  let current = "";
  let done = false;
  let wake: (() => void) | undefined;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let next = 0;
  const notify = () => {
    clearTimeout(timer);
    timer = undefined;
    wake?.();
    wake = undefined;
  };
  const result = read((text) => {
    current = text;
    if (!wake || timer !== undefined) return;
    const delay = next - performance.now();
    if (delay <= 0) notify();
    else timer = setTimeout(notify, delay);
  })
    .then(
      (text) => ({ ok: true as const, text }),
      (error) => ({ ok: false as const, error }),
    )
    .finally(() => {
      done = true;
      notify();
    });
  try {
    let previous = "";
    while (!done) {
      if (previous !== current && performance.now() >= next) {
        previous = current;
        yield current;
        next = performance.now() + interval;
      } else {
        await new Promise<void>((resolve) => {
          wake = resolve;
          if (previous !== current) timer = setTimeout(notify, next - performance.now());
        });
      }
    }
    const final = await result;
    if (!final.ok) {
      if (current !== previous) yield current;
      throw final.error;
    }
    return final.text || current;
  } finally {
    clearTimeout(timer);
    wake = undefined;
  }
}
