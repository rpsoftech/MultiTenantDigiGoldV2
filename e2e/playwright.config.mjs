import { defineConfig, devices } from '@playwright/test';
import { SHOP_URL } from './lib/compose.mjs';

const DEMO_URL = 'http://localhost:4100';

// Every screen is checked at desktop and phone width, in the light and the dark system theme.
const sizes = {
  desktop: devices['Desktop Chrome'],
  phone: { ...devices['Desktop Chrome'], viewport: { width: 360, height: 780 }, isMobile: true, hasTouch: true },
};
const projects = Object.entries(sizes).flatMap(([size, use]) =>
  ['light', 'dark'].map((colorScheme) => ({ name: `${size}-${colorScheme}`, use: { ...use, colorScheme } })),
);

const demoProjects = projects.map((p) => ({
  name: `demo-${p.name}`,
  use: { ...p.use, baseURL: DEMO_URL },
  testMatch: 'demo/*.spec.mjs',
}));

export default defineConfig({
  testDir: './tests',
  // Sign in is limited per address, so the tests run one after another.
  workers: 1,
  forbidOnly: !!process.env.CI,
  retries: 0,
  reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
  use: { baseURL: SHOP_URL, trace: 'retain-on-failure', locale: 'en-IN' },
  projects: [
    ...projects.map((p) => ({ ...p, testMatch: 'stack/*.spec.mjs' })),
    ...demoProjects,
    // The accessibility check itself, on pages of its own.
    { name: 'checker', testMatch: 'a11y.spec.mjs', use: sizes.desktop },
    // Stops the api, so it runs after everything else.
    {
      name: 'outage',
      testMatch: 'outage.spec.mjs',
      dependencies: [...projects, ...demoProjects].map((p) => p.name).concat('checker'),
      use: sizes.desktop,
    },
  ],
  // The web app with its demo data, for the screens the api has no routes for yet. "npm run build:demo" builds it.
  webServer: {
    command: 'node ../apps/web/dist/e2e-demo/server/server.mjs',
    url: DEMO_URL,
    env: { PORT: '4100', APP_ENV: 'local' },
    reuseExistingServer: !process.env.CI,
  },
});
