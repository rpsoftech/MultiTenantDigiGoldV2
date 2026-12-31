import { TenantConfig } from '@digigold/config-schema';
import { ConfigCache } from './cache';
import { Answer, LivePageConfig } from './page-config';
import { sleep, withRetry } from './retry';

export type Screen =
  | { kind: 'loading' }
  | { kind: 'ready'; config: TenantConfig; sipEnabled?: boolean }
  | { kind: 'not_found' }
  | { kind: 'suspended' }
  | { kind: 'offline'; retry: () => void };

export interface BootstrapOptions {
  cache: ConfigCache;
  fetchConfig: () => Promise<Answer>;
  show: (screen: Screen) => void;
  wait?: (ms: number) => Promise<void>;
}

/**
 * Shows the cached pages at once when there are any, then asks the server, so that a saved change reaches the app.
 * Without a cache it waits for the server and offers another try when that fails.
 */
export async function bootstrap(options: BootstrapOptions): Promise<void> {
  const { cache, fetchConfig, show, wait = sleep } = options;
  const cached = await cache.read();
  show(cached ? ready(cached) : { kind: 'loading' });

  let answer: Answer;
  try {
    answer = await withRetry(fetchConfig, wait);
  } catch (error) {
    console.error(error instanceof Error ? error.message : error);
    if (!cached) show({ kind: 'offline', retry: () => void bootstrap(options) });
    return;
  }

  if (answer.kind === 'gone') {
    await cache.clear();
    show({ kind: answer.reason });
    return;
  }
  await cache.write(answer.live);
  // Drawing the same pages again would only lose the reader's place.
  if (!cached || JSON.stringify(ready(cached)) !== JSON.stringify(ready(answer.live))) {
    show(ready(answer.live));
  }
}

function ready({ config, sipEnabled }: LivePageConfig): Screen {
  return { kind: 'ready', config, sipEnabled };
}
