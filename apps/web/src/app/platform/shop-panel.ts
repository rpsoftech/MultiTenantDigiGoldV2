import { ACTING_READY, ACTING_TOKEN } from '../staff/acting-messages';

/**
 * Opens the shop's acting page in a new window and hands it the token once, when it says it is ready. Only a message
 * from that window at the shop's origin counts, and the token is posted to that origin only. Returns a function that
 * stops waiting, or null when the window was blocked.
 */
export function openShopPanel(window: Window, domain: string, token: () => string | null): (() => void) | null {
  const url = new URL(`${window.location.protocol}//${domain}/admin/acting`);
  url.port = window.location.port;
  const shop = window.open(url.href, '_blank');
  if (!shop) return null;
  const listen = (e: MessageEvent) => {
    if (e.origin !== url.origin || e.source !== shop || (e.data as { type?: unknown } | null)?.type !== ACTING_READY) return;
    stop();
    const t = token();
    if (t) shop.postMessage({ type: ACTING_TOKEN, token: t }, url.origin);
  };
  const stop = () => window.removeEventListener('message', listen);
  window.addEventListener('message', listen);
  return stop;
}
