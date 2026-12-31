import { SectionConfig, TenantConfig } from '@digigold/config-schema';
import { Screen } from './bootstrap';
import { t } from './i18n';

/**
 * Draws a screen as a page of its own. The app uses it while there is no shop to show; once there is one, app.ts puts
 * the customer screens between the header, hero and footer made by `home`. Text is only ever set as text, never as
 * markup.
 */
export function render(root: HTMLElement, screen: Screen | { kind: 'not_configured' }): void {
  const doc = root.ownerDocument;
  switch (screen.kind) {
    case 'ready':
      root.replaceChildren(...home(doc, screen.config));
      return;
    case 'offline': {
      const button = element(doc, 'button', t('app.retry'));
      button.addEventListener('click', screen.retry);
      root.replaceChildren(element(doc, 'p', t('app.offline')), button);
      return;
    }
    default:
      root.replaceChildren(element(doc, 'p', t(MESSAGES[screen.kind])));
  }
}

const MESSAGES = {
  loading: 'app.loading',
  not_configured: 'app.notConfigured',
  not_found: 'app.notFound',
  suspended: 'app.suspended',
} as const;

export function home(doc: Document, config: TenantConfig): HTMLElement[] {
  const style = doc.documentElement.style;
  style.setProperty('--primary', config.theme.primaryColor);
  style.setProperty('--bg', config.theme.backgroundColor);
  style.setProperty('--text', config.theme.textColor);
  return (config.pages['home']?.sections ?? []).flatMap((s) => section(doc, s));
}

function section(doc: Document, s: SectionConfig): HTMLElement[] {
  switch (s.type) {
    case 'header': {
      doc.title = s.props.brandName;
      return [block(doc, 'header', s.variant, [element(doc, 'strong', s.props.brandName)])];
    }
    case 'hero': {
      const parts = [element(doc, 'h1', t(s.props.titleKey))];
      if (s.props.subtitleKey) parts.push(element(doc, 'p', t(s.props.subtitleKey)));
      return [block(doc, 'section', s.variant, parts)];
    }
    case 'footer':
      return [block(doc, 'footer', s.variant, [element(doc, 'p', t(s.props.noteKey))])];
    default:
      return [];
  }
}

function block(doc: Document, tag: string, variant: string, children: HTMLElement[]): HTMLElement {
  const node = doc.createElement(tag);
  node.className = `v-${variant}`;
  node.append(...children);
  return node;
}

function element(doc: Document, tag: string, text: string): HTMLElement {
  const node = doc.createElement(tag);
  node.textContent = text;
  return node;
}
