// @vitest-environment jsdom
import { sampleConfig } from '@digigold/config-schema';
import { describe, expect, it, vi } from 'vitest';
import { render } from './render';

const root = () => document.body.appendChild(document.createElement('main'));

describe('render', () => {
  it('draws the home page with the tenant theme and name', () => {
    const el = root();
    render(el, { kind: 'ready', config: sampleConfig('Asha Gold') });
    expect(el.querySelector('header')!.textContent).toBe('Asha Gold');
    expect(el.querySelector('h1')!.textContent).toBe('Save in gold, a little every day');
    expect(document.title).toBe('Asha Gold');
    expect(document.documentElement.style.getPropertyValue('--primary')).toBe('#b8860b');
  });

  it('shows tenant text as text', () => {
    const el = root();
    render(el, { kind: 'ready', config: sampleConfig('<img src=x>') });
    expect(el.querySelector('img')).toBeNull();
    expect(el.textContent).toContain('<img src=x>');
  });

  it('retries from the offline screen', () => {
    const el = root();
    const retry = vi.fn();
    render(el, { kind: 'offline', retry });
    el.querySelector('button')!.click();
    expect(retry).toHaveBeenCalledOnce();
  });

  it.each(['loading', 'not_configured', 'not_found', 'suspended'] as const)('has words for %s', (kind) => {
    const el = root();
    render(el, { kind });
    expect(el.textContent).not.toMatch(/^app\./);
  });
});
