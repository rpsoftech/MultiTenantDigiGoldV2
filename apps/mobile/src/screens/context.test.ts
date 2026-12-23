// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest';
import { ApiError } from '../api';
import { Context, fill } from './context';

const context = { doc: document, signedOut: () => undefined } as unknown as Context;

function later() {
  let resolve!: (nodes: Node[]) => void;
  let reject!: (error: unknown) => void;
  const promise = new Promise<Node[]>((yes, no) => ([resolve, reject] = [yes, no]));
  return { promise, resolve, reject };
}

describe('fill', () => {
  it.each(['answer', 'failure'])('ignores the %s of a load that a newer one replaced', async (kind) => {
    vi.spyOn(console, 'error').mockImplementation(() => undefined);
    const into = document.createElement('div');
    const older = later();
    const newer = later();
    const first = fill(context, into, () => older.promise);
    const second = fill(context, into, () => newer.promise);
    newer.resolve([document.createTextNode('new')]);
    await second;
    if (kind === 'answer') older.resolve([document.createTextNode('old')]);
    else older.reject(new ApiError(500, 'internal'));
    await first;
    expect(into.textContent).toBe('new');
  });
});
