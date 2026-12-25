import { KeyValueStore } from './cache';

/** The part of the secure storage plugin the app needs: the Android Keystore and the iOS Keychain. */
export interface SecureItems {
  getItem(key: string): Promise<string | null>;
  setItem(key: string, value: string): Promise<void>;
  removeItem(key: string): Promise<void>;
}

/**
 * The sign in tokens in the phone's secure storage. What an older version of the app left in plain storage is moved
 * once and deleted there. Plain storage is never written: when secure storage fails, the customer signs in again.
 */
export function secureStore(secure: SecureItems, plain: KeyValueStore): KeyValueStore {
  const moves = new Map<string, Promise<void>>();

  /** Safe to be cut off after any step: the next start finishes it. */
  const move = async (key: string): Promise<void> => {
    const marker = `secure:${key}`;
    const old = (await plain.get({ key })).value;
    if ((await plain.get({ key: marker })).value === null) {
      // The Keychain outlives an uninstall, so what is there before the first use is not this install's.
      await secure.removeItem(key).catch((error) => console.error(error));
      if (old !== null) await secure.setItem(key, old).catch((error) => console.error(error));
      await plain.set({ key: marker, value: '1' });
    }
    // With the marker set the secure copy is the newer one, and the plain one only has to go.
    if (old !== null) await plain.remove({ key });
  };

  const moved = (key: string): Promise<void> => {
    let done = moves.get(key);
    if (!done) {
      done = move(key).catch((error) => {
        moves.delete(key);
        throw error;
      });
      moves.set(key, done);
    }
    return done;
  };

  return {
    async get({ key }) {
      await moved(key);
      return { value: await secure.getItem(key) };
    },
    async set({ key, value }) {
      await moved(key);
      await secure.setItem(key, value);
    },
    async remove({ key }) {
      await moved(key);
      await secure.removeItem(key);
    },
  };
}

/** For the web build, which only serves tests: nothing outlives the page. */
export function memoryStore(): KeyValueStore {
  const data = new Map<string, string>();
  return {
    get: async ({ key }) => ({ value: data.get(key) ?? null }),
    set: async ({ key, value }) => void data.set(key, value),
    remove: async ({ key }) => void data.delete(key),
  };
}
