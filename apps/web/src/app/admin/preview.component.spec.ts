import { TestBed } from '@angular/core/testing';
import { InMemoryConfigSource, sampleConfig } from '@digigold/config-schema';
import { AdminPreviewComponent } from './preview.component';
import { CONFIG_SOURCE } from '../tenant/config-source';
import { TenantService } from '../tenant/tenant.service';

async function setup() {
  const source = new InMemoryConfigSource();
  source.addTenant('t1', ['shop.test'], sampleConfig('Shop'));
  TestBed.configureTestingModule({
    providers: [
      { provide: CONFIG_SOURCE, useValue: source },
      { provide: TenantService, useValue: { tenantId: async () => 't1' } },
    ],
  });
  const f = TestBed.createComponent(AdminPreviewComponent);
  await f.whenStable();
  f.detectChanges();
  return { f, el: f.nativeElement as HTMLElement, source };
}

const variantOf = (cfg: any, type: string) => cfg.pages.home.sections.find((s: any) => s.type === type).variant;

describe('AdminPreviewComponent', () => {
  it('shows the draft banner and version list', async () => {
    const { el } = await setup();
    expect(el.querySelector('.banner')?.textContent).toContain('Draft preview');
    expect(el.querySelectorAll('.versions li').length).toBe(1);
  });

  it('changing a variant updates the preview but not the public config', async () => {
    const { f, el, source } = await setup();
    f.componentInstance.setVariant('header', 'minimal');
    f.detectChanges();
    expect(el.querySelector('header')?.classList).toContain('v-minimal');
    const pub = await source.getPublished('t1');
    expect(variantOf(pub!.config, 'header')).toBe('classic');
  });

  it('saving a draft does not publish', async () => {
    const { f, source } = await setup();
    f.componentInstance.setVariant('hero', 'plain');
    await f.componentInstance.saveDraft();
    expect((await source.getPublished('t1'))!.version).toBe(1);
    expect(variantOf(await source.getDraft('t1'), 'hero')).toBe('plain');
  });

  it('publish makes a new live version', async () => {
    const { f, el, source } = await setup();
    f.componentInstance.setVariant('footer', 'simple');
    await f.componentInstance.publish();
    f.detectChanges();
    const pub = await source.getPublished('t1');
    expect(pub!.version).toBe(2);
    expect(variantOf(pub!.config, 'footer')).toBe('simple');
    expect(el.querySelectorAll('.versions li').length).toBe(2);
    expect(el.querySelector('.msg')?.textContent).toContain('Published.');
  });

  it('rollback publishes old version again', async () => {
    const { f, el, source } = await setup();
    f.componentInstance.setVariant('header', 'centered');
    await f.componentInstance.publish();
    f.detectChanges();
    (el.querySelector('button.rollback') as HTMLButtonElement).click();
    await f.whenStable();
    f.detectChanges();
    const pub = await source.getPublished('t1');
    expect(pub!.version).toBe(3);
    expect(variantOf(pub!.config, 'header')).toBe('classic');
    expect(el.querySelector('.msg')?.textContent).toContain('Rolled back.');
  });

  it('shows an error message when an action fails', async () => {
    const { f, el, source } = await setup();
    source.publish = async () => {
      throw new Error('boom');
    };
    await f.componentInstance.publish();
    f.detectChanges();
    expect(el.querySelector('.msg')?.textContent).toContain('Something went wrong.');
  });

  it('changes variant through the select element', async () => {
    const { f, el, source } = await setup();
    const select = el.querySelector('select') as HTMLSelectElement;
    select.value = 'centered';
    select.dispatchEvent(new Event('change'));
    f.detectChanges();
    expect(el.querySelector('header')?.classList).toContain('v-centered');
    expect(variantOf((await source.getPublished('t1'))!.config, 'header')).toBe('classic');
  });

  it('save and publish buttons work through clicks', async () => {
    const { f, el, source } = await setup();
    (el.querySelector('button.save') as HTMLButtonElement).click();
    await f.whenStable();
    f.detectChanges();
    expect(el.querySelector('.msg')?.textContent).toContain('Draft saved.');
    expect((await source.getPublished('t1'))!.version).toBe(1);
    (el.querySelector('button.publish') as HTMLButtonElement).click();
    await f.whenStable();
    f.detectChanges();
    expect((await source.getPublished('t1'))!.version).toBe(2);
  });
});

describe('AdminPreviewComponent without a tenant', () => {
  async function setupNull(tenantId: () => Promise<string | null>) {
    const source = new InMemoryConfigSource();
    TestBed.configureTestingModule({
      providers: [
        { provide: CONFIG_SOURCE, useValue: source },
        { provide: TenantService, useValue: { tenantId } },
      ],
    });
    const f = TestBed.createComponent(AdminPreviewComponent);
    await f.whenStable();
    f.detectChanges();
    return { f, el: f.nativeElement as HTMLElement, source };
  }

  it('shows not found and disables controls for unknown host', async () => {
    const { el } = await setupNull(async () => null);
    expect(el.querySelector('.missing')?.textContent).toContain('This shop is not available.');
    for (const b of Array.from(el.querySelectorAll('button'))) expect((b as HTMLButtonElement).disabled).toBe(true);
    for (const s of Array.from(el.querySelectorAll('select'))) expect((s as HTMLSelectElement).disabled).toBe(true);
  });

  it('actions do nothing but report an error', async () => {
    const { f, el, source } = await setupNull(async () => null);
    const spy = vi.spyOn(source, 'publish');
    await f.componentInstance.publish();
    await f.componentInstance.saveDraft();
    await f.componentInstance.rollback(1);
    f.detectChanges();
    expect(spy).not.toHaveBeenCalled();
    expect(el.querySelector('.msg')?.textContent).toContain('Something went wrong.');
  });

  it('handles an init failure', async () => {
    const { el } = await setupNull(async () => {
      throw new Error('boom');
    });
    expect(el.querySelector('.missing')).not.toBeNull();
    expect(el.querySelector('.msg')?.textContent).toContain('Something went wrong.');
  });
});
