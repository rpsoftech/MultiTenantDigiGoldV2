import { TestBed } from '@angular/core/testing';
import { sampleConfig } from '@digigold/config-schema';
import { HomeComponent } from './home.component';
import { TenantService } from './tenant/tenant.service';

async function render(load: () => Promise<unknown>) {
  TestBed.configureTestingModule({ providers: [{ provide: TenantService, useValue: { load } }] });
  const f = TestBed.createComponent(HomeComponent);
  await f.whenStable();
  await new Promise((r) => setTimeout(r));
  f.detectChanges();
  return f.nativeElement as HTMLElement;
}

describe('HomeComponent', () => {
  it('renders the tenant page when context loads', async () => {
    const el = await render(async () => ({ tenantId: 't', version: 1, config: sampleConfig('Home Shop') }));
    expect(el.querySelector('app-page-renderer')).not.toBeNull();
    expect(el.textContent).toContain('Home Shop');
    expect(el.querySelector('.missing')).toBeNull();
  });

  it('shows not found when no tenant', async () => {
    const el = await render(async () => null);
    expect(el.querySelector('app-page-renderer')).toBeNull();
    expect(el.querySelector('.missing')?.textContent).toContain('This shop is not available.');
  });

  it('shows not found when loading fails', async () => {
    const el = await render(async () => {
      throw new Error('boom');
    });
    expect(el.querySelector('.missing')?.textContent).toContain('This shop is not available.');
  });
});
