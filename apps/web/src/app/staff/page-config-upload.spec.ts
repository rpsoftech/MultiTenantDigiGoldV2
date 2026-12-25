import { HttpBackend, HttpEventType, HttpXhrBackend, provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { sampleConfig, TenantConfig } from '@digigold/config-schema';
import { expectAllTranslated, markedTranslation, settle } from '../../testing/dom';
import { PageConfigApi, PageConfigVersion } from './page-config-api';
import { PageConfigComponent } from './page-config.component';
import { StaffAuthService } from './staff-auth.service';

const URL = '/v1/media/0198f3a1-7c2e-7b4a-9d10-5e3f2a1b4c6d';
const version = (n: number, config: TenantConfig = sampleConfig('Live Shop')): PageConfigVersion => ({
  version: n, schema_version: 1, live: true, published_at: '2026-12-01T10:00:00Z', config,
});

/** The page with its own HTTP calls answered by the test, and the header's form open. */
async function setup(enabled = true) {
  sessionStorage.clear();
  const api = {
    live: vi.fn().mockResolvedValue(version(2)),
    versions: vi.fn().mockResolvedValue([version(2)]),
    version: vi.fn(),
    save: vi.fn().mockImplementation(async (base: number, c: TenantConfig) => version(base + 1, c)),
    restore: vi.fn(),
  };
  const seen = new Set<string>();
  TestBed.configureTestingModule({
    providers: [
      provideRouter([]), provideHttpClient(), provideHttpClientTesting(),
      // Uploads go by XMLHttpRequest: in tests they reach the same mock as every other call.
      { provide: HttpXhrBackend, useExisting: HttpBackend },
      { provide: PageConfigApi, useValue: api }, markedTranslation(seen),
    ],
  });
  TestBed.inject(StaffAuthService).set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's' } });
  vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
  const http = TestBed.inject(HttpTestingController);
  const f = TestBed.createComponent(PageConfigComponent);
  const el = f.nativeElement as HTMLElement;
  // `settle` waits for open requests too, so this one only lets what has been answered run.
  const drain = async () => {
    for (let i = 0; i < 20; i++) await Promise.resolve();
    f.detectChanges();
  };
  await drain();
  http.expectOne('/v1/admin/media').flush({ enabled, max_bytes: 100, items: [] });
  await settle(f);
  const header = () => el.querySelector<HTMLElement>('li[data-type="header"]')!;
  header().querySelector<HTMLElement>('.open')!.click();
  await settle(f);
  const upload = () => el.querySelector<HTMLElement>('li[data-type="header"] app-page-config-upload');
  const link = () => header().querySelector<HTMLInputElement>('[data-field="logoUrl"]')!;
  const choose = async (size = 10) => {
    const input = upload()!.querySelector<HTMLInputElement>('input[type="file"]')!;
    const file = new File([new Uint8Array(size)], 'logo.png', { type: 'image/png' });
    Object.defineProperty(input, 'files', { configurable: true, value: [file] });
    input.dispatchEvent(new Event('change'));
    await drain();
    return file;
  };
  return { api, f, el, seen, http, drain, header, upload, link, choose };
}

describe('page editor, picture upload', () => {
  it('is not offered when the server has nowhere to keep pictures', async () => {
    const { upload, link } = await setup(false);
    expect(upload()).toBeNull();
    expect(link()).not.toBeNull();
  });

  it('shows how much is sent, fills the link in the draft and saves nothing by itself', async () => {
    const { api, f, el, seen, http, drain, upload, link, choose } = await setup();
    const file = await choose();
    const req = http.expectOne('/v1/admin/media');
    expect(req.request.method).toBe('POST');
    expect(req.request.body).toBe(file);
    expect(req.request.headers.get('Authorization')).toBe('Bearer a');
    expect(req.request.reportUploadProgress).toBe(true);
    expect(upload()!.querySelector('input')!.disabled).toBe(true);
    req.event({ type: HttpEventType.UploadProgress, loaded: 5, total: 10 });
    await drain();
    expect(upload()!.querySelector('progress')!.value).toBe(0.5);

    req.flush({ url: URL });
    await settle(f);
    expect(link().value).toBe(URL);
    expect(upload()!.querySelector('progress')).toBeNull();
    expect(upload()!.querySelector('.done')!.textContent).toContain('pageconfig.upload.done');
    expect(f.componentInstance.dirty()).toBe(true);
    expect(api.save).not.toHaveBeenCalled();
    expectAllTranslated(upload()!, seen);

    el.querySelector<HTMLElement>('.save')!.click();
    await settle(f);
    const sent = api.save.mock.calls[0]![1] as TenantConfig;
    expect((sent.pages['home']!.sections[0]!.props as { logoUrl?: string }).logoUrl).toBe(URL);
  });

  it.each([
    [415, 'not_an_image', 'pageconfig.upload.notImage'],
    [413, 'image_too_large', 'pageconfig.upload.tooLarge'],
    [413, 'http_error', 'pageconfig.upload.tooLarge'],
    [400, 'image_dimensions', 'pageconfig.upload.dimensions'],
    [409, 'media_limit', 'pageconfig.upload.full'],
    [429, 'rate_limited', 'pageconfig.upload.tooMany'],
    [503, 'upload_off', 'pageconfig.upload.off'],
    [500, 'internal', 'error.generic'],
  ])('says what a %i %s answer means and leaves the link alone', async (status, code, key) => {
    const { f, seen, http, upload, link, choose } = await setup();
    await choose();
    http.expectOne('/v1/admin/media').flush({ error: { code, message: 'words of the server' } }, { status, statusText: 'x' });
    await settle(f);
    expect(upload()!.querySelector('.err')!.textContent).toContain(key);
    expect(upload()!.textContent).not.toContain('words of the server');
    expect(link().value).toBe('');
    expect(f.componentInstance.dirty()).toBe(false);
    expectAllTranslated(upload()!, seen);
  });

  it('does not send a file over the limit the server gave', async () => {
    const { http, upload, choose } = await setup();
    await choose(101);
    http.expectNone('/v1/admin/media');
    expect(upload()!.querySelector('.err')!.textContent).toContain('pageconfig.upload.tooLarge');
  });

  it('refreshes an ended session and sends the file again', async () => {
    const { f, http, drain, link, choose } = await setup();
    await choose();
    http.expectOne('/v1/admin/media').flush({ error: { code: 'unauthorized' } }, { status: 401, statusText: 'x' });
    await drain();
    http.expectOne('/v1/auth/refresh').flush({ access_token: 'a2', refresh_token: 'r2', subject: { type: 'staff', uuid: 's' } });
    await drain();
    const again = http.expectOne('/v1/admin/media');
    expect(again.request.headers.get('Authorization')).toBe('Bearer a2');
    again.flush({ url: URL });
    await settle(f);
    expect(link().value).toBe(URL);
  });

  it('drops the link when the form was closed while the file was on its way', async () => {
    const { f, http, drain, header, choose } = await setup();
    await choose();
    const req = http.expectOne('/v1/admin/media');
    header().querySelector<HTMLElement>('.open')!.click();
    await drain();
    expect(header().querySelector('app-page-config-section')).toBeNull();
    req.flush({ url: URL });
    await settle(f);
    expect(f.componentInstance.dirty()).toBe(false);
  });
});
