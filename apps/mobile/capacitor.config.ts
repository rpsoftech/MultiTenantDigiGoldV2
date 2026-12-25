import type { CapacitorConfig } from '@capacitor/cli';

// The app id and name are per tenant. Set them in the environment before "cap add" and "cap sync".
const config: CapacitorConfig = {
  appId: process.env['APP_ID']?.trim() || 'com.example.digigold',
  appName: process.env['APP_NAME']?.trim() || 'Digi Gold',
  webDir: 'dist',
  // The bridge would otherwise write every plugin call, with its data, to the device log: the PAN and the tokens.
  loggingBehavior: 'none',
  // Requests go through the native layer, so the api needs no cross origin rules for the app.
  plugins: { CapacitorHttp: { enabled: true } },
};

export default config;
