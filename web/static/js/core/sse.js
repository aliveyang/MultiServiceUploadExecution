// 原生 ES Module：按需独立 SSE 流封装与全局事件序号幂等辅助

export function createManagedSSE(url, handlers = {}) {
  const es = new EventSource(url);
  let closed = false;

  es.onopen = () => {
    if (!closed && handlers.onOpen) handlers.onOpen();
  };
  es.onerror = err => {
    if (!closed && handlers.onError) handlers.onError(err);
  };

  if (handlers.events) {
    Object.entries(handlers.events).forEach(([eventName, fn]) => {
      es.addEventListener(eventName, ev => {
        if (closed) return;
        let payload = ev.data;
        try { payload = JSON.parse(ev.data); } catch (_) {}
        fn(payload, ev);
      });
    });
  }

  return {
    close() {
      if (closed) return;
      closed = true;
      es.close();
    },
    isClosed() {
      return closed;
    },
  };
}
