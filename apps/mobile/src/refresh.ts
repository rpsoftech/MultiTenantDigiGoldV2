/**
 * Runs `refresh` now, and again `every` milliseconds after each run has ended, for as long as `node` is on the page.
 * Nothing is asked while the app is in the background, and it is asked at once on return. The returned function asks
 * out of turn; a call while one is running is dropped.
 */
export function keepFresh(doc: Document, node: Node, refresh: () => Promise<void>, every = 10_000): () => Promise<void> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  let running = false;

  const stop = () => {
    clearTimeout(timer);
    doc.removeEventListener('visibilitychange', seen);
  };
  const run = async (): Promise<void> => {
    clearTimeout(timer);
    if (running) return;
    running = true;
    try {
      await refresh();
    } finally {
      running = false;
    }
    if (!node.isConnected) return stop();
    if (doc.visibilityState !== 'hidden') timer = setTimeout(() => void (node.isConnected ? run() : stop()), every);
  };
  const seen = () => {
    clearTimeout(timer);
    if (!node.isConnected) return stop();
    if (doc.visibilityState !== 'hidden') void run();
  };

  doc.addEventListener('visibilitychange', seen);
  void run();
  return run;
}
