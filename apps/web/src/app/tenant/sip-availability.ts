import { InjectionToken, Signal, inject, signal } from '@angular/core';
import { CanActivateFn, Router } from '@angular/router';
import { TenantConfig } from '@digigold/config-schema';

/**
 * Whether this platform takes savings plans (SIPs). The api says so next to the page config; without a payment provider
 * for them it does not, and their menus and screens are hidden. A build without the api shows them.
 */
export const SIP_ENABLED = new InjectionToken<() => Promise<boolean>>('SIP_ENABLED', {
  providedIn: 'root',
  factory: () => async () => true,
});

/** For a menu: false until the answer is here, so a link that is not offered never shows. */
export function sipMenuSignal(): Signal<boolean> {
  const on = signal(false);
  void inject(SIP_ENABLED)().then((v) => on.set(v));
  return on.asReadonly();
}

/** Keeps a SIP screen from opening, and sends the visitor to `elsewhere`. */
export function sipOnly(elsewhere: string): CanActivateFn {
  return () => {
    const router = inject(Router);
    return inject(SIP_ENABLED)().then((on) => on || router.parseUrl(elsewhere));
  };
}

/** The config without its links to SIPs and its SIP sections. */
export function withoutSips(config: TenantConfig): TenantConfig {
  const copy = structuredClone(config);
  for (const page of Object.values(copy.pages)) {
    if (!page) continue;
    page.sections = page.sections.filter((s) => s.type !== 'sip');
    for (const s of page.sections) {
      if (s.type === 'header' || s.type === 'footer') s.props.links = s.props.links.filter((l) => l.href !== '/sip');
      if (s.type === 'hero' && s.props.cta?.href === '/sip') delete s.props.cta;
    }
  }
  return copy;
}
