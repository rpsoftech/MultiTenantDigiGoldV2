import { describe, expect, it } from 'vitest';
import { buildValues, requireTenantValues } from './build-env.mjs';

const TENANT = '0f8b6c52-3a1e-4d9b-8a57-2c4f1e9d7b10';
const full = { TENANT_UUID: TENANT, API_ORIGIN: 'https://api.test/x', APP_ID: 'com.example.a', APP_NAME: 'A' };

describe('build values', () => {
  it('are empty when unset', () => {
    expect(buildValues({})).toEqual({ tenantId: '', apiOrigin: '' });
  });

  it('are normalised', () => {
    expect(requireTenantValues({ ...full, TENANT_UUID: TENANT.toUpperCase() })).toEqual({
      tenantId: TENANT,
      apiOrigin: 'https://api.test',
    });
  });

  it('refuse a malformed tenant or a plain http api', () => {
    expect(() => buildValues({ TENANT_UUID: 'shop' })).toThrow('TENANT_UUID');
    expect(() => buildValues({ API_ORIGIN: 'http://api.test' })).toThrow('https');
    expect(buildValues({ API_ORIGIN: 'http://localhost:8080' }).apiOrigin).toBe('http://localhost:8080');
  });

  it.each(Object.keys(full))('are all needed for a tenant build: %s', (name) => {
    expect(() => requireTenantValues({ ...full, [name]: '' })).toThrow(name);
  });
});
