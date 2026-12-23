import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { sampleConfig } from '@digigold/config-schema';
import { RenderMode } from '@angular/ssr';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { ApiError } from '../api/api-error';
import { routes } from '../app.routes';
import { serverRoutes } from '../app.routes.server';
import { PageConfigApi, PageConfigVersion } from './page-config-api';
import { checkConfigText, MAX_CONFIG_BYTES } from './page-config-check';
import { PageConfigComponent } from './page-config.component';
import { StaffApi } from './staff-api';
import { StaffAuthService } from './staff-auth.service';

const version = (n: number, brand: string, live = true): PageConfigVersion => ({
  version: n, schema_version: 1, live, published_at: '2026-12-01T10:00:00Z', config: sampleConfig(brand),
});

const fakeApi = () => ({
  live: vi.fn().mockResolvedValue(version(2, 'Live Shop')),
  versions: vi.fn().mockResolvedValue([version(2, 'Live Shop'), version(1, 'Old Shop', false)]),
  version: vi.fn().mockResolvedValue(version(1, 'Old Shop', false)),
  save: vi.fn().mockResolvedValue(version(3, 'New Shop')),
  restore: vi.fn().mockResolvedValue(version(3, 'Old Shop')),
});

async function setup(api = fakeApi(), signedIn = true) {
  sessionStorage.clear();
  const seen = new Set<string>();
  TestBed.configureTestingModule({
    providers: [
      provideRouter([]), { provide: PageConfigApi, useValue: api }, { provide: StaffApi, useValue: {} },
      markedTranslation(seen),
    ],
  });
  if (signedIn) {
    TestBed.inject(StaffAuthService).set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's' } });
  }
  const nav = vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
  const f = TestBed.createComponent(PageConfigComponent);
  const el = await settle(f);
  const box = () => el.querySelector<HTMLTextAreaElement>('textarea')!;
  const paste = async (text: string) => {
    box().value = text;
    box().dispatchEvent(new Event('input'));
    await settle(f);
  };
  const press = async (selector: string) => {
    el.querySelector<HTMLButtonElement>(selector)!.click();
    await settle(f);
  };
  return { api, f, el, seen, nav, box, paste, press };
}

/** The JSON, the schema's words and version numbers are data, left out of the translation check. */
const translated = (el: HTMLElement, seen: Set<string>) => {
  const copy = el.cloneNode(true) as HTMLElement;
  copy.querySelectorAll('[data-value], app-staff-nav, textarea').forEach((n) => n.remove());
  expectAllTranslated(copy, seen);
};

describe('checkConfigText', () => {
  it('accepts a valid config', () => {
    expect(checkConfigText(JSON.stringify(sampleConfig())).ok).toBe(true);
  });

  it('names what is wrong', () => {
    const bad = sampleConfig();
    bad.theme.primaryColor = 'red';
    expect(checkConfigText(JSON.stringify(bad))).toEqual({
      ok: false, key: 'pageconfig.invalid', details: ['theme.primaryColor must be a #rrggbb color'],
    });
    expect(checkConfigText('{"a":')).toMatchObject({ ok: false, key: 'pageconfig.notJson' });
  });

  it('refuses a document larger than the api takes', () => {
    const big = sampleConfig('x'.repeat(MAX_CONFIG_BYTES));
    expect(checkConfigText(JSON.stringify(big))).toMatchObject({ ok: false, details: [`config is larger than ${MAX_CONFIG_BYTES} bytes`] });
  });
});

describe('PageConfigComponent', () => {
  it('has a browser rendered route', () => {
    expect(routes.some((r) => r.path === 'admin/page-config')).toBe(true);
    expect(serverRoutes.find((r) => r.path === 'admin/page-config')?.renderMode).toBe(RenderMode.Client);
  });

  it('sends a signed out visitor to the sign in', async () => {
    const { api, nav } = await setup(fakeApi(), false);
    expect(nav).toHaveBeenCalledWith(['/admin/login'], { queryParams: { return: '/admin/page-config' } });
    expect(api.live).not.toHaveBeenCalled();
  });

  it('shows the live JSON and the versions', async () => {
    const { el, box, seen } = await setup();
    expect(JSON.parse(box().value)).toEqual(sampleConfig('Live Shop'));
    expect(el.querySelectorAll('section[data-version]')).toHaveLength(2);
    translated(el, seen);
  });

  it('saves valid JSON from the version it came from', async () => {
    const { api, el, box, paste, press } = await setup();
    await paste(JSON.stringify(sampleConfig('New Shop')));
    await press('.save');
    expect(api.save).toHaveBeenCalledWith(2, sampleConfig('New Shop'));
    expect(el.textContent).toContain('pageconfig.saved');
    expect(box().value).toContain('New Shop');
    await press('.save');
    expect(api.save).toHaveBeenLastCalledWith(3, sampleConfig('New Shop'));
  });

  it('does not send JSON that fails the check', async () => {
    const { api, el, paste, press, seen } = await setup();
    await paste('{"schemaVersion":1}');
    await press('.save');
    expect(api.save).not.toHaveBeenCalled();
    expect(el.querySelector('.problems')?.textContent).toContain('pages must be an object');
    translated(el, seen);
    await paste(JSON.stringify(sampleConfig()));
    await press('.check-json');
    expect(el.querySelector('.problems')).toBeNull();
    expect(el.textContent).toContain('pageconfig.ok');
  });

  it("shows the server's reason when it refuses", async () => {
    const api = fakeApi();
    api.save.mockRejectedValue(new ApiError(400, 'invalid_config', 'invalid config: pages.home is required'));
    const { el, press } = await setup(api);
    await press('.save');
    expect(el.querySelector('.problems')?.textContent).toContain('pages.home is required');
  });

  it('keeps the edits when someone else saved first', async () => {
    const api = fakeApi();
    api.save.mockRejectedValue(new ApiError(409, 'version_conflict'));
    const { el, box, paste, press } = await setup(api);
    await paste(JSON.stringify(sampleConfig('Mine')));
    await press('.save');
    expect(el.textContent).toContain('error.pageConfigChanged');
    expect(box().value).toContain('Mine');
  });

  it('views an older version without touching the editor', async () => {
    const { api, el, box, press } = await setup();
    await press('[data-version="1"] .view');
    expect(api.version).toHaveBeenCalledWith(1);
    expect(el.querySelector('pre')?.textContent).toContain('Old Shop');
    expect(box().value).toContain('Live Shop');
    await press('[data-version="1"] .view');
    expect(el.querySelector('pre')).toBeNull();
  });

  it('restores only after a second press', async () => {
    const { api, el, box, press } = await setup();
    expect(el.querySelector('[data-version="2"] .restore')).toBeNull();
    await press('[data-version="1"] .restore');
    expect(api.restore).not.toHaveBeenCalled();
    await press('.restore-yes');
    expect(api.restore).toHaveBeenCalledWith(2, 1);
    expect(box().value).toContain('Old Shop');
  });
});
