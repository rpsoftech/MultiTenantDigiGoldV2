import { provideHttpClient } from '@angular/common/http';
import { provideHttpClientTesting } from '@angular/common/http/testing';
import { Type } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { expectAllTranslated, markedTranslation, settle } from '../testing/dom';
import { ApiClient } from './api/api-client';
import { routes } from './app.routes';
import { CustomerAuthService } from './auth/customer-auth.service';
import { CustomerLinksComponent } from './customer-extra/customer-links.component';
import { CustomerPageComponent } from './sections/customer/customer-page.component';
import { StaffApi } from './staff/staff-api';
import { StaffNavComponent } from './staff/staff-nav.component';
import { TenantService } from './tenant/tenant.service';

/** Screens no menu links to, on purpose. Any other new route needs a link. */
const UNLINKED = [
  '', // the shop's public home page
  'login', // where a signed out customer is sent
  'admin/acting', // opened by the platform screens in a window of its own
  'admin/login', // where signed out staff are sent
  'admin/customers/:uuid', // opened from the customer list and the transaction list
  'admin/forgot', // linked from the staff sign in
  'admin/reset', // opened from the emailed link
  'admin/preview', // demo builds only
  'admin/page-config/preview', // the inside of the page editor's preview frame
  '**',
];

/** The platform screens have a menu of their own (`app-platform-nav`). */
const inMenu = (path: string) => !UNLINKED.includes(path) && !/^platform(\/|$)/.test(path);

function setup<T>(component: Type<T>, providers: unknown[] = []) {
  sessionStorage.clear();
  const seen = new Set<string>();
  TestBed.configureTestingModule({ providers: [provideRouter([]), markedTranslation(seen), ...(providers as [])] });
  TestBed.inject(CustomerAuthService).set({
    token_type: 'Bearer', access_token: 'a', access_expires_at: '', refresh_token: 'r', refresh_expires_at: '',
    subject: { type: 'customer', uuid: 'c' },
  });
  // Staff screens send a visitor without a staff session away; there are no routes to go to here.
  vi.spyOn(TestBed.inject(Router), 'navigate').mockResolvedValue(true);
  const f = TestBed.createComponent(component);
  return { f, el: f.nativeElement as HTMLElement, seen };
}

const hrefs = (el: Element) => Array.from(el.querySelectorAll('a'), (a) => a.getAttribute('href')!);

describe('navigation', () => {
  it('has a menu link for every route, and a route for every link', async () => {
    const staff = setup(StaffNavComponent, [{ provide: StaffApi, useValue: {} }]);
    const customer = TestBed.createComponent(CustomerLinksComponent);
    const inStaff = hrefs(await settle(staff.f));
    const inCustomer = hrefs(await settle(customer));
    const paths = routes.filter((r) => inMenu(r.path!)).map((r) => `/${r.path}`);

    // Owner screens belong in the staff menu and customer screens in the customer one.
    expect([...inStaff].sort(), 'staff menu').toEqual(paths.filter((p) => p.startsWith('/admin/')).sort());
    expect([...inCustomer].sort(), 'customer menu').toEqual(paths.filter((p) => !p.startsWith('/admin/')).sort());
  });

  it('shows its menu on every screen a menu links to', async () => {
    const ctx = { tenantId: 't', version: 1, config: { theme: {}, pages: {} } };
    for (const route of routes.filter((r) => inMenu(r.path!))) {
      TestBed.resetTestingModule();
      const screen = (await route.loadComponent!()) as Type<unknown>;
      // The customer session is there and the staff one is not: owner screens ask for nothing, but still draw.
      const { f, el } = setup(screen, [
        provideHttpClient(), provideHttpClientTesting(),
        { provide: TenantService, useValue: { load: async () => ctx } },
      ]);
      if (route.data) f.componentRef.setInput('page', route.data['page']);
      f.detectChanges();
      for (let i = 0; i < 20; i++) await Promise.resolve();
      f.detectChanges();
      const menu = route.path!.startsWith('admin/') ? 'app-staff-nav' : 'app-customer-links';
      expect(el.querySelector(`${menu} a`), route.path).not.toBeNull();
    }
  });

  it('shows the customer links above a customer page', async () => {
    const ctx = { tenantId: 't', version: 1, config: { theme: {}, pages: {} } };
    const { f, seen } = setup(CustomerPageComponent, [{ provide: TenantService, useValue: { load: async () => ctx } }]);
    f.componentRef.setInput('page', 'vault');
    const el = await settle(f);
    expect(hrefs(el)).toContain('/invoices');
    expect(el.querySelectorAll('button.signout').length).toBe(1);
    expectAllTranslated(el, seen);
  });

  it('signs the customer out from the links and goes to sign in', async () => {
    const api = { logout: vi.fn().mockResolvedValue(undefined) };
    const { f } = setup(CustomerLinksComponent, [{ provide: ApiClient, useValue: api }]);
    const nav = vi.spyOn(TestBed.inject(Router), 'navigateByUrl').mockResolvedValue(true);
    const el = await settle(f);
    el.querySelector<HTMLButtonElement>('button.signout')!.click();
    await settle(f);
    expect(api.logout).toHaveBeenCalled();
    expect(nav).toHaveBeenCalledWith('/login');
  });
});
