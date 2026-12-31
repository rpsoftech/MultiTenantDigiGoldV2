import { FetchError } from './page-config';

/** Waits between attempts, so there is one more attempt than entries. */
export const RETRY_DELAYS_MS = [1_000, 2_000, 4_000, 8_000];

export const sleep = (ms: number): Promise<void> => new Promise((resolve) => setTimeout(resolve, ms));

export async function withRetry<T>(
  attempt: () => Promise<T>,
  wait: (ms: number) => Promise<void> = sleep,
  delays: readonly number[] = RETRY_DELAYS_MS,
): Promise<T> {
  for (let i = 0; ; i++) {
    try {
      return await attempt();
    } catch (error) {
      const delay = delays[i];
      if (delay === undefined || (error instanceof FetchError && !error.retryable)) throw error;
      await wait(delay);
    }
  }
}
