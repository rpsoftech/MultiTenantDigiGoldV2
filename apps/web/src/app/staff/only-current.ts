/**
 * Runs `fn`, dropping its failure when a newer request has replaced it, so a late error is not shown over the
 * answer the user is waiting for or already has.
 */
export async function onlyCurrent(current: () => boolean, fn: () => Promise<void>): Promise<void> {
  try {
    await fn();
  } catch (e) {
    if (current()) throw e;
  }
}
