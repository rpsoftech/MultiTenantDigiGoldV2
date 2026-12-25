import { Poller } from './poller';

function fakeDocument() {
  const listeners = new Set<() => void>();
  const doc = {
    hidden: false,
    addEventListener: (_: string, l: () => void) => listeners.add(l),
    removeEventListener: (_: string, l: () => void) => listeners.delete(l),
    show(visible: boolean) {
      doc.hidden = !visible;
      listeners.forEach((l) => l());
    },
    listeners,
  };
  return doc;
}

describe('Poller', () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  const make = (task: () => Promise<void>) => {
    const doc = fakeDocument();
    return { doc, poller: new Poller(task, doc as unknown as Document) };
  };
  const pass = (ms: number) => vi.advanceTimersByTimeAsync(ms);

  it('runs every 10 seconds', async () => {
    const task = vi.fn().mockResolvedValue(undefined);
    await make(task).poller.run();
    await pass(9_999);
    expect(task).toHaveBeenCalledTimes(1);
    await pass(1);
    expect(task).toHaveBeenCalledTimes(2);
    await pass(10_000);
    expect(task).toHaveBeenCalledTimes(3);
  });

  it('never runs two at once', async () => {
    let release!: () => void;
    const task = vi.fn().mockImplementation(() => new Promise<void>((r) => (release = r)));
    const { poller, doc } = make(task);
    void poller.run();
    await pass(60_000);
    void poller.run();
    doc.show(false);
    doc.show(true);
    expect(task).toHaveBeenCalledTimes(1);
    release();
    await pass(0);
    // What was asked for meanwhile follows the one in flight.
    expect(task).toHaveBeenCalledTimes(2);
  });

  it('waits longer after each failure, up to a minute, and returns to 10 seconds', async () => {
    const task = vi.fn().mockRejectedValue(new Error('down'));
    await make(task).poller.run();
    for (const [wait, calls] of [[20_000, 2], [40_000, 3], [60_000, 4], [60_000, 5]] as const) {
      await pass(wait - 1);
      expect(task).toHaveBeenCalledTimes(calls - 1);
      await pass(1);
      expect(task).toHaveBeenCalledTimes(calls);
    }
    task.mockResolvedValue(undefined);
    await pass(60_000);
    await pass(10_000);
    expect(task).toHaveBeenCalledTimes(7);
  });

  it('stops while hidden and runs at once when shown', async () => {
    const task = vi.fn().mockResolvedValue(undefined);
    const { poller, doc } = make(task);
    await poller.run();
    doc.show(false);
    await pass(120_000);
    expect(task).toHaveBeenCalledTimes(1);
    doc.show(true);
    expect(task).toHaveBeenCalledTimes(2);
  });

  it('stop ends the timer and the listener', async () => {
    const task = vi.fn().mockResolvedValue(undefined);
    const { poller, doc } = make(task);
    await poller.run();
    poller.stop();
    doc.show(true);
    await pass(60_000);
    expect(task).toHaveBeenCalledTimes(1);
    expect(doc.listeners.size).toBe(0);
  });
});
