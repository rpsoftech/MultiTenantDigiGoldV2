import { PageConfigAnswer } from './api-config-source';

/** Reads `sip_enabled` from the page config route, once. Anything but a clear "false" leaves SIPs shown. */
export function apiSipEnabled(transport: (host: string) => Promise<PageConfigAnswer>, host: () => string): () => Promise<boolean> {
  let asked: Promise<boolean> | null = null;
  return () =>
    (asked ??= (async () => {
      try {
        const answer = await transport(host());
        if (answer.status === 200) return (JSON.parse(answer.body) as { sip_enabled?: unknown }).sip_enabled !== false;
      } catch (error) {
        console.error(error instanceof Error ? error.message : error);
      }
      // No answer: ask again next time. The api still refuses a new plan.
      asked = null;
      return true;
    })());
}
