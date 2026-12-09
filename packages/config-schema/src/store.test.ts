import { beforeEach, describe, expect, it } from 'vitest';
import { sampleConfig } from './fixtures';
import { InMemoryConfigSource } from './store';
import { ConfigValidationError } from './validate';

describe('InMemoryConfigSource', () => {
  let src: InMemoryConfigSource;
  beforeEach(() => {
    src = new InMemoryConfigSource(() => new Date('2026-01-01T00:00:00Z'));
    src.addTenant('t1', ['one.test'], sampleConfig('One'));
    src.addTenant('t2', ['two.test'], sampleConfig('Two'));
  });

  it('resolves tenant by host, ignoring case and port', async () => {
    expect(await src.resolveTenant('One.test:4000')).toBe('t1');
    expect(await src.resolveTenant('two.test')).toBe('t2');
    expect(await src.resolveTenant('other.test')).toBeNull();
  });

  it('starts with version 1 published', async () => {
    const p = await src.getPublished('t1');
    expect(p?.version).toBe(1);
    expect(p?.createdAt).toBe('2026-01-01T00:00:00.000Z');
  });

  it('draft does not change published until publish', async () => {
    const d = sampleConfig('Draft');
    await src.saveDraft('t1', d);
    expect((await src.getDraft('t1'))?.pages['home']?.sections[0]).toEqual(d.pages['home']?.sections[0]);
    const pub = await src.getPublished('t1');
    expect((pub?.config.pages['home']?.sections[0] as any).props.brandName).toBe('One');
    const v2 = await src.publish('t1');
    expect(v2.version).toBe(2);
    expect((await src.getPublished('t1'))?.version).toBe(2);
  });

  it('draft falls back to published', async () => {
    expect((await src.getDraft('t1'))?.theme).toEqual(sampleConfig().theme);
  });

  it('publish without draft fails', async () => {
    await expect(src.publish('t1')).rejects.toThrow(/no draft/);
  });

  it('rejects invalid draft', async () => {
    await expect(src.saveDraft('t1', {} as any)).rejects.toThrow(ConfigValidationError);
  });

  it('rollback publishes a copy of the old version as a new version', async () => {
    await src.saveDraft('t1', sampleConfig('Two-ish'));
    await src.publish('t1');
    const rolled = await src.rollback('t1', 1);
    expect(rolled.version).toBe(3);
    expect((rolled.config.pages['home']?.sections[0] as any).props.brandName).toBe('One');
    const all = await src.listVersions('t1');
    expect(all.map((v) => v.version)).toEqual([1, 2, 3]);
    expect((all[1]?.config.pages['home']?.sections[0] as any).props.brandName).toBe('Two-ish');
  });

  it('rollback to missing version fails and keeps the draft', async () => {
    await src.saveDraft('t1', sampleConfig('Pending'));
    await expect(src.rollback('t1', 9)).rejects.toThrow(/not found/);
    expect(((await src.getDraft('t1'))?.pages['home']?.sections[0] as any).props.brandName).toBe('Pending');
    expect((await src.getPublished('t1'))?.version).toBe(1);
  });

  it('successful rollback clears the draft', async () => {
    await src.saveDraft('t1', sampleConfig('Pending'));
    await src.rollback('t1', 1);
    expect(((await src.getDraft('t1'))?.pages['home']?.sections[0] as any).props.brandName).toBe('One');
  });

  it('keeps tenants isolated', async () => {
    await src.saveDraft('t1', sampleConfig('Changed'));
    await src.publish('t1');
    expect((await src.getPublished('t2'))?.version).toBe(1);
    expect(((await src.getPublished('t2'))?.config.pages['home']?.sections[0] as any).props.brandName).toBe('Two');
  });

  it('returned data is a copy', async () => {
    const p = await src.getPublished('t1');
    (p!.config.theme as any).primaryColor = '#000000';
    expect((await src.getPublished('t1'))?.config.theme.primaryColor).toBe('#b8860b');
  });

  it('unknown tenant throws', async () => {
    await expect(src.listVersions('nope')).rejects.toThrow(/unknown tenant/);
  });
});
