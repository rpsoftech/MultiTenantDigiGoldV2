import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { customerPages, sampleConfig, SectionConfig, TenantConfig } from '@digigold/config-schema';
import { settle } from '../../testing/dom';
import { StaffAuthService } from './staff-auth.service';
import { PageConfigPreviewFrameComponent } from './page-config-preview-frame.component';
import { PREVIEW_DRAFT, PREVIEW_READY } from './page-config-preview-messages';
import { PageConfigPreviewComponent } from './page-config-preview.component';

const message = (data: unknown, source: Window | null, origin = location.origin) =>
  window.dispatchEvent(new MessageEvent('message', { data, source, origin }));

/** One page holding every kind of section. */
function everySection(): TenantConfig {
  const config = sampleConfig('Draft Shop');
  const sections: SectionConfig[] = [...config.pages['home']!.sections];
  for (const page of Object.values(customerPages())) sections.push(...page.sections.filter((s) => !['header', 'footer'].includes(s.type)));
  config.pages['home'] = { sections };
  return config;
}

describe('page preview frame', () => {
  async function setup() {
    TestBed.configureTestingModule({ providers: [provideRouter([]), provideHttpClient(), provideHttpClientTesting()] });
    // The staff member who opens a preview is signed in.
    TestBed.inject(StaffAuthService).set({ access_token: 'a', refresh_token: 'r', subject: { type: 'staff', uuid: 's' } });
    const f = TestBed.createComponent(PageConfigPreviewFrameComponent);
    const el = await settle(f);
    return { f, el, http: TestBed.inject(HttpTestingController) };
  }

  it('draws every section with the real renderer, inert, without a single call to the api', async () => {
    const { f, el, http } = await setup();
    message({ type: PREVIEW_DRAFT, config: everySection(), page: 'home' }, window);
    await settle(f);
    for (const tag of ['header', 'hero', 'footer', 'balance', 'passbook', 'buy', 'sip', 'withdrawal']) {
      expect(el.querySelector(`app-${tag}-section`), tag).not.toBeNull();
    }
    expect(el.querySelector('.brand')?.textContent).toBe('Draft Shop');
    expect(el.querySelector('app-page-renderer')?.closest('[inert]')).not.toBeNull();
    http.verify();
  });

  it('takes a draft from its own editor only', async () => {
    const { f, el } = await setup();
    const data = { type: PREVIEW_DRAFT, config: sampleConfig(), page: 'home' };
    message(data, window, 'https://elsewhere.test');
    message(data, null);
    message({ ...data, config: { schemaVersion: 1 } }, window);
    message({ ...data, type: 'something-else' }, window);
    await settle(f);
    expect(el.querySelector('app-page-renderer')).toBeNull();
    message(data, window);
    await settle(f);
    expect(el.querySelector('app-page-renderer')).not.toBeNull();
  });

  it('shows markup in a text as text', async () => {
    const { f, el } = await setup();
    message({ type: PREVIEW_DRAFT, config: sampleConfig('<img src=x onerror=alert(1)>'), page: 'home' }, window);
    await settle(f);
    expect(el.querySelector('.brand')?.textContent).toBe('<img src=x onerror=alert(1)>');
    expect(el.querySelector('img')).toBeNull();
  });
});

describe('page preview', () => {
  async function setup() {
    TestBed.configureTestingModule({});
    const f = TestBed.createComponent(PageConfigPreviewComponent);
    f.componentRef.setInput('config', sampleConfig('One'));
    const el = await settle(f);
    const frame = el.querySelector('iframe')!;
    const post = vi.spyOn(frame.contentWindow!, 'postMessage').mockImplementation(() => undefined);
    return { f, el, frame, post };
  }

  it('hands the frame the draft when it is ready, and every change after that', async () => {
    const { f, frame, post } = await setup();
    message({ type: PREVIEW_READY }, window);
    await settle(f);
    expect(post).not.toHaveBeenCalled();
    message({ type: PREVIEW_READY }, frame.contentWindow);
    await settle(f);
    expect(post).toHaveBeenLastCalledWith({ type: PREVIEW_DRAFT, config: sampleConfig('One'), page: 'home' }, location.origin);
    f.componentRef.setInput('config', sampleConfig('Two'));
    f.componentRef.setInput('page', 'buy');
    await settle(f);
    expect(post).toHaveBeenLastCalledWith({ type: PREVIEW_DRAFT, config: sampleConfig('Two'), page: 'buy' }, location.origin);
  });

  it('is a sandboxed frame at phone or desktop width', async () => {
    const { f, el, frame } = await setup();
    expect(frame.getAttribute('sandbox')).toBe('allow-scripts allow-same-origin');
    expect(frame.style.width).toBe('360px');
    el.querySelector<HTMLButtonElement>('[data-size="desktop"]')!.click();
    await settle(f);
    expect(frame.style.width).toBe('1280px');
  });
});
