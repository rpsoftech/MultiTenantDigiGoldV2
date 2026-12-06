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
});
