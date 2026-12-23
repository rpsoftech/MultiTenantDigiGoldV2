import { afterEach, describe, expect, it, vi } from 'vitest';

async function load(appId, appName) {
  vi.stubEnv('APP_ID', appId);
  vi.stubEnv('APP_NAME', appName);
  vi.resetModules();
  return (await import('../capacitor.config.ts')).default;
}

describe('capacitor config', () => {
  afterEach(() => vi.unstubAllEnvs());

  it('takes the app id and name from the environment', async () => {
    await expect(load('com.example.shop', 'Shop')).resolves.toMatchObject({ appId: 'com.example.shop', appName: 'Shop' });
  });

  it.each(['', '  '])('falls back when they are blank: "%s"', async (blank) => {
    await expect(load(blank, blank)).resolves.toMatchObject({ appId: 'com.example.digigold', appName: 'Digi Gold' });
  });
});
